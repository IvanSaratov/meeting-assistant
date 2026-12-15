package postgres

import (
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker/local"
)

type speechFunc func(context.Context, io.Reader) (string, error)

func (f speechFunc) Transcribe(ctx context.Context, input io.Reader) (string, error) {
	return f(ctx, input)
}

func TestTranscribeMeeting(t *testing.T) {
	db := testDB(t)
	db.SetMaxOpenConns(1)
	store := NewMetadataStore(db)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	calls := 0
	var transcript string
	client := speechFunc(func(ctx context.Context, input io.Reader) (string, error) {
		calls++
		text, err := speech.TestClient{}.Transcribe(ctx, input)
		transcript = text
		return text, err
	})
	service, err := meetings.NewRecordingService(meetings.RecordingConfig{
		Metadata: store, Queue: store, Files: NewFileStore(db), Speech: client,
		Summarize: func(context.Context, io.Reader) (string, error) {
			t.Error("summary requested without an explicit command")
			return "", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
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
	text, err := service.ReadResult(ctx, id, worker.OperationTranscribe)
	if err != nil || text == "" || text != transcript {
		t.Fatalf("ReadResult returned %q, %v; want %q", text, err, transcript)
	}
	again, err := service.Start(ctx, id, worker.OperationTranscribe)
	if err != nil || again != (meetings.StartResult{Text: text}) || calls != 1 {
		t.Fatalf("second Start returned %+v, %v with %d calls; want saved text and one call", again, err, calls)
	}
	record, err := store.Status(ctx, id)
	if err != nil || record.Transcription.TaskID != start.TaskID || record.Transcription.Attempt != 1 ||
		record.Transcription.State != "transcribed" || record.Summary.TaskID != 0 {
		t.Fatalf("after second Start: %+v, %v; want only the original transcription task", record, err)
	}
}
