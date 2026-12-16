package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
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

func TestDatabaseOutageHTTP(t *testing.T) {
	err := fmt.Errorf("private: %w", storage.ErrDatabaseUnavailable)
	h := handlers{recordings: recordingStub{
		accept: func(context.Context, string, io.Reader) (int64, error) { return 0, err },
		list:   func(context.Context) ([]meetings.MeetingListItem, error) { return nil, err },
		status: func(context.Context, int64) (meetings.MeetingStatus, error) { return meetings.MeetingStatus{}, err },
		open:   func(context.Context, int64) (io.ReadCloser, error) { return nil, err },
		read:   func(context.Context, int64, worker.Operation) (string, error) { return "", err },
		start: func(context.Context, int64, worker.Operation) (meetings.StartResult, error) {
			return meetings.StartResult{}, err
		},
	}}
	for _, tc := range []struct{ method, path string }{
		{"GET", "/meetings"},
		{"GET", "/meetings/42/status"},
		{"GET", "/meetings/42/original"},
		{"GET", "/meetings/42/summary"},
		{"POST", "/meetings/42/transcribe"},
		{"POST", "/meetings"},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set("Idempotency-Key", "delivery-1")
			w := httptest.NewRecorder()
			h.routes().ServeHTTP(w, req)
			checkJSON(t, w, 503, `{"error":"database_unavailable"}`)
		})
	}
}

func TestMeetingErrors(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		err          error
		status       int
		code         string
	}{
		{"GET", "transcript", storage.ErrMeetingNotFound, 404, "meeting_not_found"},
		{"GET", "summary", meetings.ErrResultNotReady, 409, "result_not_ready"},
		{"GET", "transcript", worker.ErrTaskFailed, 409, "task_failed"},
		{"GET", "summary", errors.New("disk failure"), 500, "internal_error"},
		{"POST", "transcribe", storage.ErrFileNotFound, 500, "file_unavailable"},
		{"POST", "summarize", meetings.ErrTranscriptionNotReady, 409, "transcription_not_ready"},
		{"POST", "transcribe/retry", meetings.ErrTaskNotStarted, 409, "task_not_started"},
		{"POST", "summarize/retry", meetings.ErrProviderDisabled, 503, "provider_disabled"},
	} {
		err := fmt.Errorf("private: %w", tc.err)
		run := func(context.Context, int64, worker.Operation) (meetings.StartResult, error) {
			return meetings.StartResult{}, err
		}
		h := handlers{recordings: recordingStub{
			start: run, retry: run,
			read: func(context.Context, int64, worker.Operation) (string, error) { return "partial", err },
		}}
		checkJSON(t, requestAPI(h, tc.method, "/meetings/42/"+tc.path), tc.status, `{"error":"`+tc.code+`"}`)
	}
}
