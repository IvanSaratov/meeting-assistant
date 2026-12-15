package postgres

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage/disk"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker/local"
	"github.com/lib/pq"
)

func claimTask(t *testing.T, store *MetadataStore) worker.Task {
	t.Helper()
	task, ok, err := store.Claim(context.Background())
	if err != nil || !ok {
		t.Fatalf("Claim: got %+v, %t, %v; want a task", task, ok, err)
	}
	return task
}

func checkPublishedText(t *testing.T, ctx context.Context, service *meetings.RecordingService, task worker.Task, want string) {
	t.Helper()
	got, err := service.ReadResult(ctx, task.MeetingID, task.Operation)
	if err != nil || got != want {
		t.Fatalf("ReadResult(%d, %s): got %d bytes, %v; want %d bytes", task.MeetingID, task.Operation, len(got), err, len(want))
	}
}

func TestCompleteTaskAfterRollbackAndRetry(t *testing.T) {
	ctx := context.Background()
	db := testDB(t)
	store := NewMetadataStore(db)
	service := recordingService(t, db)
	id := register(t, store, storage.RecordingRegistration{Key: storage.FileKey{1}, Size: 1})
	insertCreatedTask(t, db, id, "transcribe")
	first := claimTask(t, store)

	// Запись объекта проходит, но PostgreSQL отклоняет публикацию ключа.
	if _, err := db.Exec("ALTER TABLE processing_tasks ADD CONSTRAINT block_result CHECK (result_key IS NULL)"); err != nil {
		t.Fatal(err)
	}
	err := service.CompleteTask(ctx, first, "Первый ответ")
	var pgErr *pq.Error
	if !errors.As(err, &pgErr) || pgErr.Constraint != "block_result" {
		t.Fatalf("expected publication to roll back, got %v", err)
	}
	var objects int
	if err := db.QueryRow("SELECT count(*) FROM recording_originals").Scan(&objects); err != nil || objects != 1 {
		t.Fatalf("after rollback: got %d objects, %v; want one saved object", objects, err)
	}
	status, err := service.Status(ctx, id)
	if err != nil || status.State != meetings.StateProcessing {
		t.Fatalf("after rollback: got %+v, %v; want processing", status, err)
	}
	if got, err := service.ReadResult(ctx, id, first.Operation); !errors.Is(err, meetings.ErrResultNotReady) || got != "" {
		t.Fatalf("after rollback: got %q, %v; want no published result", got, err)
	}
	if err := store.FailTask(ctx, first, "publication failed"); err != nil {
		t.Fatal(err)
	}
	status, err = service.Status(ctx, id)
	if err != nil || status.State != meetings.StateFailed || status.ErrorMessage != "publication failed" {
		t.Fatalf("after failure: got %+v, %v", status, err)
	}

	if _, err := db.Exec("ALTER TABLE processing_tasks DROP CONSTRAINT block_result"); err != nil {
		t.Fatal(err)
	}
	if err := store.Retry(ctx, first); err != nil {
		t.Fatal(err)
	}
	second := claimTask(t, store)
	if second.ID != first.ID || second.Attempt != first.Attempt+1 {
		t.Fatalf("retry: got %+v after %+v", second, first)
	}
	if err := service.CompleteTask(ctx, first, "Первый ответ"); !errors.Is(err, worker.ErrTaskNotActive) {
		t.Fatalf("stale success: got %v, want ErrTaskNotActive", err)
	}
	if err := store.FailTask(ctx, first, "late failure"); !errors.Is(err, worker.ErrTaskNotActive) {
		t.Fatalf("stale failure: got %v, want ErrTaskNotActive", err)
	}
	text := strings.Repeat("Новый ответ.\n", 16000) + "Конец.\n"
	if err := service.CompleteTask(ctx, second, text); err != nil {
		t.Fatal(err)
	}
	record, err := store.Status(ctx, id)
	if err != nil || record.Transcription.State != "transcribed" || record.Transcription.ErrorMessage != "" {
		t.Fatalf("after retry: got %+v, %v", record, err)
	}
	checkPublishedText(t, ctx, service, second, text)
}

type lostCompletionReply struct {
	storage.MetadataStore
	err error
}

func (s lostCompletionReply) CompleteTask(ctx context.Context, task worker.Task, key storage.FileKey) error {
	if err := s.MetadataStore.CompleteTask(ctx, task, key); err != nil {
		return err
	}
	return s.err
}

func TestCompleteTaskLostReply(t *testing.T) {
	ctx := context.Background()
	db := testDB(t)
	store := NewMetadataStore(db)
	id := register(t, store, storage.RecordingRegistration{Key: storage.FileKey{1}, Size: 1})
	insertCreatedTask(t, db, id, "summarize")
	task := claimTask(t, store)
	files, err := disk.NewFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	lost := errors.New("database response lost")
	service, err := meetings.NewRecordingService(meetings.RecordingConfig{
		Files: files, Metadata: lostCompletionReply{store, lost},
	})
	if err != nil {
		t.Fatal(err)
	}
	const text = "Выжимка.\nПоследняя строка.\n"
	if err := service.CompleteTask(ctx, task, text); !errors.Is(err, lost) {
		t.Fatalf("got %v, want lost response", err)
	}
	if err := store.FailTask(ctx, task, "timeout"); !errors.Is(err, worker.ErrTaskNotActive) {
		t.Fatalf("late failure: got %v, want ErrTaskNotActive", err)
	}
	if err := service.CompleteTask(ctx, task, "Другой текст"); !errors.Is(err, worker.ErrTaskNotActive) {
		t.Fatalf("second publication: got %v, want ErrTaskNotActive", err)
	}
	status, err := service.Status(ctx, id)
	if err != nil || status.Summary.State != meetings.StateSummarized || status.Summary.ErrorMessage != "" {
		t.Fatalf("after lost response: got %+v, %v", status, err)
	}
	checkPublishedText(t, ctx, service, task, text)
}

func TestWorkerContinuesAfterProviderFailure(t *testing.T) {
	db := testDB(t)
	store := NewMetadataStore(db)
	const reason = "Сервис выжимки недоступен"
	service, err := meetings.NewRecordingService(meetings.RecordingConfig{
		Metadata: store, Queue: store, Files: NewFileStore(db),
		Speech: speechFunc(func(context.Context, io.Reader) (string, error) {
			return "Вторая встреча", nil
		}),
		LLM: llmFunc(func(context.Context, string) (string, error) {
			return "", meetings.TaskError(reason)
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	first := register(t, store, storage.RecordingRegistration{Key: storage.FileKey{1}, Size: 1})
	second, err := service.AcceptRecording(ctx, "second", strings.NewReader("audio"))
	if err != nil {
		t.Fatal(err)
	}
	insertCreatedTask(t, db, first, "transcribe")
	transcription := claimTask(t, store)
	if err := service.CompleteTask(ctx, transcription, "Первая встреча"); err != nil {
		t.Fatal(err)
	}
	insertCreatedTask(t, db, first, "summarize")
	insertCreatedTask(t, db, second, "transcribe")

	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	w, err := local.NewWorker(store, func(ctx context.Context, task worker.Task) error {
		err := service.HandleTask(ctx, task)
		if err == nil && task.MeetingID == second {
			cancel()
		}
		return err
	}, local.Config{Concurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Run(runCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run returned %v, want cancellation after the second task", err)
	}
	status, err := service.Status(ctx, first)
	if err != nil || status.Summary.State != meetings.StateFailed || status.Summary.ErrorMessage != reason ||
		status.Transcription.State != meetings.StateTranscribed {
		t.Fatalf("first meeting: got %+v, %v", status, err)
	}
	status, err = service.Status(ctx, second)
	if err != nil || status.State != meetings.StateTranscribed {
		t.Fatalf("second meeting: got %+v, %v", status, err)
	}
	checkPublishedText(t, ctx, service, transcription, "Первая встреча")
	checkPublishedText(t, ctx, service, worker.Task{MeetingID: second, Operation: worker.OperationTranscribe}, "Вторая встреча")
}

func TestWorkerReportsFailureWriteError(t *testing.T) {
	db := testDB(t)
	db.SetMaxOpenConns(1)
	store := NewMetadataStore(db)
	service, err := meetings.NewRecordingService(meetings.RecordingConfig{
		Metadata: store, Queue: store, Files: NewFileStore(db), Speech: speech.TestClient{},
	})
	if err != nil {
		t.Fatal(err)
	}
	id, err := service.AcceptRecording(context.Background(), "first", strings.NewReader("audio"))
	if err != nil {
		t.Fatal(err)
	}
	insertCreatedTask(t, db, id, "transcribe")
	if _, err := db.Exec("ALTER TABLE processing_tasks ADD CONSTRAINT block_failure CHECK (state <> 'failed')"); err != nil {
		t.Fatal(err)
	}
	w, err := local.NewWorker(store, service.HandleTask, local.Config{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = w.Run(ctx)
	var pgErr *pq.Error
	if !errors.As(err, &pgErr) || pgErr.Constraint != "block_failure" {
		t.Fatalf("Run returned %v, want the error from saving the failure", err)
	}
	status, err := service.Status(ctx, id)
	if err != nil || status.State != meetings.StateProcessing || status.ErrorMessage != "" {
		t.Fatalf("after rollback: got %+v, %v", status, err)
	}
}
