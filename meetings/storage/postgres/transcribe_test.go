package postgres

import (
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/internal/testmeeting"
	"github.com/IvanSaratov/meeting-assistant/meetings/llm"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker/local"
)

type speechFunc func(context.Context, io.Reader) (string, error)

func (f speechFunc) Transcribe(ctx context.Context, input io.Reader) (string, error) {
	return f(ctx, input)
}

type llmFunc func(context.Context, string) (string, error)

func (f llmFunc) Summarize(ctx context.Context, transcript string) (string, error) {
	return f(ctx, transcript)
}

func TestTranscribeMeeting(t *testing.T) {
	db := testDB(t)
	db.SetMaxOpenConns(1)
	store := NewMetadataStore(db)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	speechCalls, llmCalls := 0, 0
	client := speechFunc(func(ctx context.Context, input io.Reader) (string, error) {
		speechCalls++
		return speech.TestClient{}.Transcribe(ctx, input)
	})
	summarizer := llmFunc(func(ctx context.Context, text string) (string, error) {
		llmCalls++
		if text != testmeeting.Transcript {
			t.Error("LLM received a different transcript")
		}
		if llmCalls == 1 {
			return "неполный ответ", errors.New("LLM unavailable")
		}
		return llm.TestClient{}.Summarize(ctx, text)
	})
	service := processingService(t, store, client, summarizer)
	file, err := os.Open("../../speech/testdata/meeting.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	id, err := service.AcceptRecording(ctx, "delivery", file)
	if err != nil {
		t.Fatal(err)
	}
	start, err := service.Start(ctx, id, worker.OperationTranscribe)
	if err != nil || start.TaskID == 0 || start.Text != "" {
		t.Fatalf("Start returned %+v, %v; want a queued task", start, err)
	}
	runOne := func() {
		t.Helper()
		runCtx, stop := context.WithCancel(ctx)
		defer stop()
		w, err := local.NewWorker(store, func(ctx context.Context, task worker.Task) error {
			if err := service.HandleTask(ctx, task); err != nil {
				return err
			}
			stop()
			return nil
		}, local.Config{})
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Run(runCtx); !errors.Is(err, context.Canceled) {
			t.Fatalf("Run returned %v, want cancellation after handling the task", err)
		}
	}
	runOne()
	text, err := service.ReadResult(ctx, id, worker.OperationTranscribe)
	if err != nil || text != testmeeting.Transcript {
		t.Fatalf("ReadResult returned %q, %v; want %q", text, err, testmeeting.Transcript)
	}
	again, err := service.Start(ctx, id, worker.OperationTranscribe)
	if err != nil || again != (meetings.StartResult{Text: text}) || speechCalls != 1 || llmCalls != 0 {
		t.Fatalf("second Start returned %+v, %v with %d speech and %d LLM calls", again, err, speechCalls, llmCalls)
	}
	record, err := store.Status(ctx, id)
	if err != nil || record.Transcription.TaskID != start.TaskID || record.Transcription.Attempt != 1 ||
		record.Transcription.State != "transcribed" || record.Summary.TaskID != 0 {
		t.Fatalf("after second Start: %+v, %v; want only the original transcription task", record, err)
	}

	const op = worker.OperationSummarize
	summary, err := service.Start(ctx, id, op)
	if err != nil || summary.TaskID == 0 || summary.TaskID == start.TaskID || llmCalls != 0 {
		t.Fatalf("start summary: %+v, %v with %d LLM calls", summary, err, llmCalls)
	}
	runOne()
	if got, err := service.ReadResult(ctx, id, op); got != "" || !errors.Is(err, worker.ErrTaskFailed) {
		t.Fatalf("after LLM failure: got %q, %v; want no summary", got, err)
	}
	failed, err := service.Status(ctx, id)
	if err != nil || failed.State != meetings.StateFailed || failed.ErrorMessage != "Не удалось составить выжимку" ||
		failed.Summary.State != meetings.StateFailed || failed.Summary.ErrorMessage != failed.ErrorMessage ||
		failed.Transcription.State != meetings.StateTranscribed || failed.Transcription.ErrorMessage != "" {
		t.Fatalf("status after summary failure: %+v, %v", failed, err)
	}
	if retry, err := service.Retry(ctx, id, op); err != nil || retry != summary {
		t.Fatalf("retry summary: %+v, %v; want %+v", retry, err, summary)
	}
	runOne()
	after, err := store.Status(ctx, id)
	if err != nil || after.Transcription != record.Transcription || after.Summary.TaskID != summary.TaskID ||
		after.Summary.Attempt != 2 || after.Summary.State != "summarized" || after.Summary.ResultKey == record.Transcription.ResultKey {
		t.Fatalf("after summary retry: %+v, %v", after, err)
	}
	completed, err := service.Status(ctx, id)
	if err != nil || completed.State != meetings.StateCompleted || completed.ErrorMessage != "" ||
		completed.Transcription != failed.Transcription || completed.Summary.State != meetings.StateSummarized ||
		completed.Summary.ErrorMessage != "" || !completed.StateChangedAt.Equal(completed.Summary.StateChangedAt) {
		t.Fatalf("status after summary retry: %+v, %v", completed, err)
	}
	checkPublishedText(t, ctx, service, worker.Task{MeetingID: id, Operation: worker.OperationTranscribe}, text)
	checkPublishedText(t, ctx, service, worker.Task{MeetingID: id, Operation: op}, testmeeting.Summary)
	if speechCalls != 1 || llmCalls != 2 {
		t.Fatalf("got %d speech and %d LLM calls; want 1 and 2", speechCalls, llmCalls)
	}
}
