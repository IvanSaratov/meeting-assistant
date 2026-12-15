package postgres

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

func TestConcurrentRetries(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db := testDB(t)
	store := NewMetadataStore(db)
	audio := strings.Repeat("audio\x00\xff", 50000)
	transcript := strings.Repeat("Текст встречи.\n", 15000)
	id, err := recordingService(t, db).AcceptRecording(ctx, "delivery", strings.NewReader(audio))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		op            worker.Operation
		input, output string
	}{
		{worker.OperationTranscribe, audio, transcript},
		{worker.OperationSummarize, transcript, "Выжимка"},
	} {
		calls := 0
		process := func(_ context.Context, input io.Reader) (string, error) {
			calls++
			if calls == 1 {
				_, _ = io.CopyN(io.Discard, input, 10)
				return "", meetings.TaskError("Сбой провайдера")
			}
			got, err := io.ReadAll(input)
			if err != nil || string(got) != tc.input {
				t.Fatalf("retry %s read %d bytes, %v; want %d", tc.op, len(got), err, len(tc.input))
			}
			return tc.output, nil
		}
		service, err := meetings.NewRecordingService(meetings.RecordingConfig{
			Metadata: store, Queue: store, Files: NewFileStore(db),
			Speech: speechFunc(process),
			LLM: llmFunc(func(ctx context.Context, text string) (string, error) {
				return process(ctx, strings.NewReader(text))
			}),
		})
		if err != nil {
			t.Fatal(err)
		}
		start, err := service.Start(ctx, id, tc.op)
		if err != nil {
			t.Fatal(err)
		}
		handle := func() error {
			task := claimTask(t, store)
			if task.ID != start.TaskID || task.Operation != tc.op || task.Attempt != int64(calls+1) {
				t.Fatalf("unexpected task %+v on call %d", task, calls+1)
			}
			return service.HandleTask(ctx, task)
		}
		if err := handle(); err != nil {
			t.Fatal(err)
		}
		if _, err := service.Start(ctx, id, tc.op); !errors.Is(err, worker.ErrTaskFailed) {
			t.Fatalf("Start after failure: %v", err)
		}
		before, err := store.Status(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		type response struct {
			result meetings.StartResult
			err    error
		}
		begin := make(chan struct{})
		responses := make(chan response, 2)
		for range 2 {
			go func() {
				<-begin
				got, err := service.Retry(ctx, id, tc.op)
				responses <- response{got, err}
			}()
		}
		close(begin)
		for range 2 {
			r := <-responses
			if r.err != nil || r.result != start {
				t.Fatalf("retry returned %+v, %v; want %+v", r.result, r.err, start)
			}
		}
		if err := handle(); err != nil {
			t.Fatal(err)
		}
		if got, err := service.Retry(ctx, id, tc.op); err != nil || got.TaskID != 0 || got.Text != tc.output {
			t.Fatalf("retry after success: task %d, %d bytes, %v", got.TaskID, len(got.Text), err)
		}
		if _, ok, err := store.Claim(ctx); err != nil || ok || calls != 2 {
			t.Fatalf("extra task=%t, calls=%d, error=%v", ok, calls, err)
		}
		after, err := store.Status(ctx, id)
		if err != nil || after.Transcription.ErrorMessage != "" || after.Summary.ErrorMessage != "" {
			t.Fatalf("after retry: %+v, %v", after, err)
		}
		if tc.op == worker.OperationSummarize && after.Transcription != before.Transcription {
			t.Fatal("retrying the summary changed the transcription")
		}
	}
}

func TestRetryCannotRepeatNewerFailure(t *testing.T) {
	ctx := context.Background()
	db := testDB(t)
	store := NewMetadataStore(db)
	id := register(t, store, storage.RecordingRegistration{Key: storage.FileKey{1}, Size: 1})
	insertCreatedTask(t, db, id, "transcribe")
	first := claimTask(t, store)
	if err := store.FailTask(ctx, first, "first"); err != nil {
		t.Fatal(err)
	}
	if err := store.Retry(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := store.FailTask(ctx, claimTask(t, store), "second"); err != nil {
		t.Fatal(err)
	}
	if err := store.Retry(ctx, first); !errors.Is(err, worker.ErrTaskNotActive) {
		t.Fatalf("late retry: got %v, want ErrTaskNotActive", err)
	}
	status, err := store.Status(ctx, id)
	if err != nil || status.Transcription.State != "failed" || status.Transcription.ErrorMessage != "second" {
		t.Fatalf("late retry changed newer failure: %+v, %v", status, err)
	}
}
