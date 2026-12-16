package main

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

func TestMeetingCommands(t *testing.T) {
	for _, op := range []worker.Operation{worker.OperationTranscribe, worker.OperationSummarize} {
		path := "/meetings/7/" + string(op)
		for _, retry := range []bool{false, true} {
			result := meetings.StartResult{TaskID: 19}
			run := func(ctx context.Context, id int64, got worker.Operation) (meetings.StartResult, error) {
				if ctx.Err() != nil || id != 7 || got != op {
					t.Fatalf("unexpected command: %v %d %s", ctx.Err(), id, got)
				}
				return result, nil
			}
			service := recordingStub{start: run}
			if retry {
				service = recordingStub{retry: run}
				path += "/retry"
			}
			h := handlers{recordings: service}
			checkJSON(t, requestAPI(h, "POST", path), 202, `{"task_id":19}`)
			result = meetings.StartResult{Text: "Первый абзац.\nКонец."}
			checkJSON(t, requestAPI(h, "POST", path), 200, `{"text":"Первый абзац.\nКонец."}`)
			if w := requestAPI(handlers{}, "GET", path); w.Code != 405 {
				t.Fatalf("GET %s: %d", path, w.Code)
			}
		}
	}
}

func TestMeetingCommandErrors(t *testing.T) {
	for _, tc := range []struct {
		path   string
		err    error
		status int
		code   string
	}{
		{"transcribe", storage.ErrMeetingNotFound, 404, "meeting_not_found"},
		{"transcribe", storage.ErrFileNotFound, 500, "file_unavailable"},
		{"transcribe", worker.ErrTaskFailed, 409, "task_failed"},
		{"summarize", meetings.ErrTranscriptionNotReady, 409, "transcription_not_ready"},
		{"transcribe/retry", meetings.ErrTaskNotStarted, 409, "task_not_started"},
		{"summarize/retry", meetings.ErrProviderDisabled, 503, "provider_disabled"},
		{"transcribe", errors.New("disk failure"), 500, "internal_error"},
	} {
		run := func(context.Context, int64, worker.Operation) (meetings.StartResult, error) {
			return meetings.StartResult{}, fmt.Errorf("private: %w", tc.err)
		}
		h := handlers{recordings: recordingStub{start: run, retry: run}}
		checkJSON(t, requestAPI(h, "POST", "/meetings/7/"+tc.path), tc.status, `{"error":"`+tc.code+`"}`)
	}
	checkJSON(t, requestAPI(handlers{}, "POST", "/meetings/-1/transcribe"), 400, `{"error":"invalid_meeting_id"}`)
	if w := requestAPI(handlers{}, "POST", "/meetings/7/unknown"); w.Code != 404 {
		t.Fatalf("unknown operation: %d", w.Code)
	}
}
