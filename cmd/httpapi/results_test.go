package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

func TestReadMeetingResults(t *testing.T) {
	transcript := strings.Repeat("Текст встречи\n", 30000) + "Последняя реплика."
	for path, tc := range map[string]struct {
		op   worker.Operation
		text string
	}{
		"transcript": {worker.OperationTranscribe, transcript},
		"summary":    {worker.OperationSummarize, "Поручение на пятницу.\n"},
	} {
		h := handlers{recordings: recordingStub{read: func(_ context.Context, id int64, op worker.Operation) (string, error) {
			if id != 42 || op != tc.op {
				t.Fatalf("unexpected meeting %d, operation %s", id, op)
			}
			return tc.text, nil
		}}}
		w := requestAPI(h, "GET", "/meetings/42/"+path)
		if w.Code != 200 || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Body.String() != tc.text {
			t.Fatalf("%s: HTTP %d, headers %v, %d bytes", path, w.Code, w.Header(), w.Body.Len())
		}
	}
}

func TestReadMeetingResultErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{storage.ErrMeetingNotFound, 404, "meeting_not_found"},
		{meetings.ErrResultNotReady, 409, "result_not_ready"},
		{worker.ErrTaskFailed, 409, "task_failed"},
		{storage.ErrFileNotFound, 500, "result_unavailable"},
		{errors.New("private"), 500, "internal_error"},
	} {
		h := handlers{recordings: recordingStub{read: func(context.Context, int64, worker.Operation) (string, error) {
			return "partial", fmt.Errorf("private: %w", tc.err)
		}}}
		checkJSON(t, requestAPI(h, "GET", "/meetings/42/transcript"), tc.status, `{"error":"`+tc.code+`"}`)
	}
	checkJSON(t, requestAPI(handlers{}, "GET", "/meetings/0/summary"), 400, `{"error":"invalid_meeting_id"}`)
}
