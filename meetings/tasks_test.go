package meetings_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

type taskMetadata struct {
	storage.MetadataStore
	current           worker.Task
	failed, completed worker.Task
	reason            string
	err               error
}

func (m *taskMetadata) Status(context.Context, int64) (storage.StatusRecord, error) {
	active := storage.OperationRecord{TaskID: m.current.ID, Attempt: m.current.Attempt, State: "processing"}
	record := storage.StatusRecord{MeetingID: m.current.MeetingID, OriginalKey: storage.FileKey{1}, Transcription: active}
	if m.current.Operation == worker.OperationSummarize {
		record.Transcription = storage.OperationRecord{State: "transcribed", ResultKey: storage.FileKey{2}}
		record.Summary = active
	}
	return record, nil
}

func TestTaskHandlerReopensInput(t *testing.T) {
	ctx := context.Background()
	const audio, transcript = "audio\x00\xff", "текст встречи"
	for _, tc := range []struct {
		op   worker.Operation
		want string
	}{
		{worker.OperationTranscribe, audio},
		{worker.OperationSummarize, transcript},
	} {
		t.Run(string(tc.op), func(t *testing.T) {
			metadata := &taskMetadata{}
			files := memoryFiles{{1}: []byte(audio), {2}: []byte(transcript)}
			service := recordingService(t, meetings.RecordingConfig{Files: files, Metadata: metadata})
			calls := 0
			handle := service.TaskHandler(func(_ context.Context, task worker.Task, input io.Reader) (string, error) {
				calls++
				if calls == 1 {
					_, _ = io.CopyN(io.Discard, input, 2)
					return "", meetings.TaskError("Сбой провайдера")
				}
				got, err := io.ReadAll(input)
				if err != nil || string(got) != tc.want {
					t.Fatalf("got %q, %v; want %q", got, err, tc.want)
				}
				return "результат", nil
			})
			task := worker.Task{ID: 73, MeetingID: 42, Operation: tc.op, Attempt: 1}
			metadata.current = task
			if err := handle(ctx, task); err != nil || metadata.failed != task {
				t.Fatalf("first attempt: %+v, %v", metadata, err)
			}
			task.Attempt++
			metadata.current = task
			if err := handle(ctx, metadata.failed); err != nil || calls != 1 {
				t.Fatalf("stale attempt: %v, %d calls", err, calls)
			}
			if err := handle(ctx, task); err != nil || metadata.completed != task || calls != 2 {
				t.Fatalf("second attempt: %+v, %v, %d calls", metadata, err, calls)
			}
		})
	}
}

func (m *taskMetadata) FailTask(_ context.Context, task worker.Task, reason string) error {
	m.failed, m.reason = task, reason
	return m.err
}

func (m *taskMetadata) CompleteTask(_ context.Context, task worker.Task, _ storage.FileKey) error {
	m.completed = task
	return m.err
}

func TestTaskHandlerRecordsFailure(t *testing.T) {
	const reason = "Исчерпан лимит распознавания речи"
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"provider", fmt.Errorf("request token=secret: %w", meetings.TaskError(reason)), reason},
		{"timeout", fmt.Errorf("request: %w", context.DeadlineExceeded), "Истекло время ожидания ответа"},
		{"internal", errors.New("request token=secret"), "Не удалось выполнить расшифровку"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metadata := &taskMetadata{}
			files := memoryFiles{{1}: []byte("audio")}
			service := recordingService(t, meetings.RecordingConfig{Files: files, Metadata: metadata})
			task := worker.Task{ID: 73, MeetingID: 42, Operation: worker.OperationTranscribe, Attempt: 2}
			metadata.current = task
			handle := service.TaskHandler(func(context.Context, worker.Task, io.Reader) (string, error) {
				return "неполный ответ", tc.err
			})
			if err := handle(context.Background(), task); err != nil {
				t.Fatal(err)
			}
			if metadata.failed != task || metadata.reason != tc.want || metadata.completed.ID != 0 || len(files) != 1 {
				t.Fatalf("got %+v and %d files, want failed task %+v with reason %q", metadata, len(files), task, tc.want)
			}
		})
	}
}

func TestTaskHandlerPersistenceErrors(t *testing.T) {
	dbErr := errors.New("database unavailable")
	providerErr := errors.New("provider unavailable")
	stale := fmt.Errorf("task: %w", worker.ErrTaskNotActive)
	for _, tc := range []struct {
		name       string
		processErr error
		storeErr   error
		want       error
	}{
		{"failure not saved", providerErr, dbErr, dbErr},
		{"success not confirmed", nil, dbErr, dbErr},
		{"late failure", providerErr, stale, nil},
		{"late success", nil, stale, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metadata := &taskMetadata{err: tc.storeErr}
			service := recordingService(t, meetings.RecordingConfig{Files: memoryFiles{{2}: []byte("текст")}, Metadata: metadata})
			task := worker.Task{ID: 73, MeetingID: 42, Operation: worker.OperationSummarize, Attempt: 2}
			metadata.current = task
			handle := service.TaskHandler(func(context.Context, worker.Task, io.Reader) (string, error) {
				return "выжимка", tc.processErr
			})
			if err := handle(context.Background(), task); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if tc.processErr == nil {
				if metadata.completed != task || metadata.failed.ID != 0 {
					t.Fatalf("unexpected publication: %+v", metadata)
				}
			} else if metadata.failed != task || metadata.reason != "Не удалось составить выжимку" || metadata.completed.ID != 0 {
				t.Fatalf("unexpected failure: %+v", metadata)
			}
		})
	}
}

func TestTaskHandlerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	task := worker.Task{ID: 73, MeetingID: 42, Operation: worker.OperationTranscribe, Attempt: 1}
	metadata := &taskMetadata{current: task}
	service := recordingService(t, meetings.RecordingConfig{Files: memoryFiles{{1}: []byte("audio")}, Metadata: metadata})
	calls := 0
	handle := service.TaskHandler(func(ctx context.Context, _ worker.Task, input io.Reader) (string, error) {
		calls++
		cancel()
		if _, err := input.Read(make([]byte, 1)); !errors.Is(err, context.Canceled) {
			t.Fatalf("read after cancellation: got %v", err)
		}
		return "", ctx.Err()
	})
	for range 2 {
		if err := handle(ctx, task); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want cancellation", err)
		}
	}
	if calls != 1 || metadata.failed.ID != 0 || metadata.completed.ID != 0 {
		t.Fatalf("after cancellation: %d calls, metadata %+v", calls, metadata)
	}
}

type cancelOnOpen struct {
	memoryFiles
	cancel context.CancelFunc
}

func (f cancelOnOpen) Open(ctx context.Context, key storage.FileKey) (io.ReadCloser, error) {
	input, err := f.memoryFiles.Open(ctx, key)
	f.cancel()
	return input, err
}

func TestTaskHandlerCanceledWhileOpeningInput(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	task := worker.Task{ID: 73, MeetingID: 42, Operation: worker.OperationTranscribe, Attempt: 2}
	files := cancelOnOpen{memoryFiles{{1}: []byte("audio")}, cancel}
	metadata := &taskMetadata{current: task}
	service := recordingService(t, meetings.RecordingConfig{Files: files, Metadata: metadata})
	handle := service.TaskHandler(func(context.Context, worker.Task, io.Reader) (string, error) {
		t.Fatal("provider called after cancellation")
		return "", nil
	})
	if err := handle(ctx, task); !errors.Is(err, context.Canceled) || metadata.failed.ID != 0 || metadata.completed.ID != 0 {
		t.Fatalf("after cancellation during Open: %v, %+v", err, metadata)
	}
}
