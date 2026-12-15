package meetings_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

type taskMetadata struct {
	storage.MetadataStore
	failed, completed worker.Task
	reason            string
	err               error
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
			files := memoryFiles{}
			service := recordingService(t, meetings.RecordingConfig{Files: files, Metadata: metadata})
			task := worker.Task{ID: 73, MeetingID: 42, Operation: worker.OperationTranscribe, Attempt: 2}
			handle := service.TaskHandler(func(context.Context, worker.Task) (string, error) {
				return "неполный ответ", tc.err
			})
			if err := handle(context.Background(), task); err != nil {
				t.Fatal(err)
			}
			if metadata.failed != task || metadata.reason != tc.want || metadata.completed.ID != 0 || len(files) != 0 {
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
			service := recordingService(t, meetings.RecordingConfig{Files: memoryFiles{}, Metadata: metadata})
			task := worker.Task{ID: 73, MeetingID: 42, Operation: worker.OperationSummarize, Attempt: 2}
			handle := service.TaskHandler(func(context.Context, worker.Task) (string, error) {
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
	metadata := &taskMetadata{}
	service := recordingService(t, meetings.RecordingConfig{Files: memoryFiles{}, Metadata: metadata})
	calls := 0
	handle := service.TaskHandler(func(ctx context.Context, _ worker.Task) (string, error) {
		calls++
		cancel()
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
