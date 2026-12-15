package postgres

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings"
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

func checkPublishedText(t *testing.T, db *sql.DB, files storage.FileStore, task worker.Task, want string) {
	t.Helper()
	var raw []byte
	err := db.QueryRow(`SELECT result_key FROM processing_tasks WHERE meeting_id = $1 AND operation = $2`,
		task.MeetingID, task.Operation).Scan(&raw)
	if err != nil {
		t.Fatal(err)
	}
	key, err := decodeFileKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	file, err := files.Open(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	got, err := io.ReadAll(file)
	if err != nil || string(got) != want {
		t.Fatalf("published text: got %d bytes, %v; want original %d bytes", len(got), err, len(want))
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
	checkPublishedText(t, db, NewFileStore(db), second, text)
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
	checkPublishedText(t, db, files, task, text)
}

func TestWorkerContinuesAfterProviderFailure(t *testing.T) {
	db := testDB(t)
	store := NewMetadataStore(db)
	service := recordingService(t, db)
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

	const reason = "Сервис выжимки недоступен"
	handle := service.TaskHandler(func(_ context.Context, task worker.Task, _ io.Reader) (string, error) {
		if task.MeetingID == first {
			return "", meetings.TaskError(reason)
		}
		return "Вторая встреча", nil
	})
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	w, err := local.NewWorker(store, func(ctx context.Context, task worker.Task) error {
		err := handle(ctx, task)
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
	files := NewFileStore(db)
	checkPublishedText(t, db, files, transcription, "Первая встреча")
	checkPublishedText(t, db, files, worker.Task{MeetingID: second, Operation: worker.OperationTranscribe}, "Вторая встреча")
}

func TestWorkerReportsFailureWriteError(t *testing.T) {
	db := testDB(t)
	db.SetMaxOpenConns(1)
	store := NewMetadataStore(db)
	service := recordingService(t, db)
	id, err := service.AcceptRecording(context.Background(), "first", strings.NewReader("audio"))
	if err != nil {
		t.Fatal(err)
	}
	insertCreatedTask(t, db, id, "transcribe")
	if _, err := db.Exec("ALTER TABLE processing_tasks ADD CONSTRAINT block_failure CHECK (state <> 'failed')"); err != nil {
		t.Fatal(err)
	}
	handle := service.TaskHandler(func(context.Context, worker.Task, io.Reader) (string, error) {
		return "", meetings.TaskError("Сервис распознавания недоступен")
	})
	w, err := local.NewWorker(store, handle, local.Config{})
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
