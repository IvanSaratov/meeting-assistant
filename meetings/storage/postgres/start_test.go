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
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

func TestStartMeetingOperations(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db := testDB(t)
	db.SetMaxOpenConns(1)
	store := NewMetadataStore(db)
	service, err := meetings.NewRecordingService(meetings.RecordingConfig{
		Metadata: store, Queue: store, Files: NewFileStore(db), Speech: speech.TestClient{},
		Summarize: func(context.Context, io.Reader) (string, error) { return "Выжимка", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	disabled := recordingService(t, db)
	id, err := service.AcceptRecording(ctx, "delivery", strings.NewReader("audio"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := disabled.Start(ctx, id, worker.OperationTranscribe); !errors.Is(err, meetings.ErrProviderDisabled) {
		t.Fatalf("disabled speech: %v", err)
	}
	if _, err := service.Start(ctx, id, worker.OperationSummarize); !errors.Is(err, meetings.ErrTranscriptionNotReady) {
		t.Fatalf("summary before transcription: %v", err)
	}
	if _, err := service.ReadResult(ctx, id, worker.OperationTranscribe); !errors.Is(err, meetings.ErrResultNotReady) {
		t.Fatalf("before start: %v, want ErrResultNotReady", err)
	}
	if _, err := service.ReadResult(ctx, id+1, worker.OperationTranscribe); !errors.Is(err, storage.ErrMeetingNotFound) {
		t.Fatalf("unknown meeting: %v, want ErrMeetingNotFound", err)
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM processing_tasks").Scan(&count); err != nil || count != 0 {
		t.Fatalf("rejected commands created %d tasks, error %v", count, err)
	}
	for _, tc := range []struct {
		op   worker.Operation
		text string
	}{
		{worker.OperationTranscribe, strings.Repeat("Расшифровка.\n", 16000) + "Конец.\n"},
		{worker.OperationSummarize, "Выжимка.\n"},
	} {
		start, err := service.Start(ctx, id, tc.op)
		if err != nil || start.TaskID <= 0 || start.Text != "" {
			t.Fatalf("start %s: %+v, %v", tc.op, start, err)
		}
		task := claimTask(t, store)
		if task.ID != start.TaskID || task.MeetingID != id || task.Operation != tc.op {
			t.Fatalf("unexpected task %+v after start %+v", task, start)
		}
		if got, err := disabled.Start(ctx, id, tc.op); err != nil || got != start {
			t.Fatalf("active %s: %+v, %v; want %+v", tc.op, got, err, start)
		}
		if err := service.CompleteTask(ctx, task, tc.text); err != nil {
			t.Fatal(err)
		}
		checkPublishedText(t, ctx, disabled, task, tc.text)
		got, err := disabled.Start(ctx, id, tc.op)
		if err != nil || got.TaskID != 0 || got.Text != tc.text {
			t.Fatalf("saved %s: task %d, %d bytes, %v; want %d bytes", tc.op, got.TaskID, len(got.Text), err, len(tc.text))
		}
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM processing_tasks").Scan(&count); err != nil || count != 2 {
		t.Fatalf("got %d tasks, error %v; want one per operation", count, err)
	}
}
