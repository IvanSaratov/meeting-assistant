package meetings_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

func TestReadResult(t *testing.T) {
	transcript := strings.Repeat("Текст встречи.\n", 16000) + "Последняя строка.\n"
	const summary = "Выжимка.\n"
	record := storage.StatusRecord{
		MeetingID:     42,
		Transcription: storage.OperationRecord{State: "transcribed", ResultKey: storage.FileKey{1}},
		Summary:       storage.OperationRecord{State: "summarized", ResultKey: storage.FileKey{2}},
	}
	files := memoryFiles{record.Transcription.ResultKey: []byte(transcript), record.Summary.ResultKey: []byte(summary)}
	service := recordingService(t, meetings.RecordingConfig{Metadata: storedMeeting(record), Files: files})
	ctx := t.Context()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	for _, tc := range []struct {
		ctx     context.Context
		id      int64
		op      worker.Operation
		want    string
		wantErr error
	}{
		{ctx, 42, "transcribe", transcript, nil},
		{ctx, 42, "summarize", summary, nil},
		{ctx, 43, "transcribe", "", storage.ErrMeetingNotFound},
		{ctx, 42, "unknown", "", worker.ErrInvalidOperation},
		{canceled, 42, "summarize", "", context.Canceled},
	} {
		got, err := service.ReadResult(tc.ctx, tc.id, tc.op)
		if got != tc.want || !errors.Is(err, tc.wantErr) {
			t.Errorf("ReadResult(%d, %s): got %d bytes, %v; want %d bytes, %v", tc.id, tc.op, len(got), err, len(tc.want), tc.wantErr)
		}
	}
}

func TestReadResultUnavailable(t *testing.T) {
	for _, tc := range []struct {
		state string
		files storage.FileStore
		want  error
	}{
		{"", memoryFiles{}, meetings.ErrResultNotReady},
		{"created", memoryFiles{}, meetings.ErrResultNotReady},
		{"processing", memoryFiles{}, meetings.ErrResultNotReady},
		{"failed", memoryFiles{}, worker.ErrTaskFailed},
		{"summarized", memoryFiles{}, storage.ErrFileNotFound},
		{"summarized", interruptedResult{}, io.ErrUnexpectedEOF},
	} {
		record := storage.StatusRecord{MeetingID: 42, Summary: storage.OperationRecord{State: tc.state}}
		service := recordingService(t, meetings.RecordingConfig{Metadata: storedMeeting(record), Files: tc.files})
		got, err := service.ReadResult(t.Context(), 42, worker.OperationSummarize)
		if got != "" || !errors.Is(err, tc.want) {
			t.Errorf("state %q: got %q, %v; want no text and %v", tc.state, got, err, tc.want)
		}
	}
}
