package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

type recordingStub struct {
	start  func(context.Context, int64, worker.Operation) (meetings.StartResult, error)
	retry  func(context.Context, int64, worker.Operation) (meetings.StartResult, error)
	read   func(context.Context, int64, worker.Operation) (string, error)
	open   func(context.Context, int64) (io.ReadCloser, error)
	accept func(context.Context, string, io.Reader) (int64, error)
	list   func(context.Context) ([]meetings.MeetingListItem, error)
	status func(context.Context, int64) (meetings.MeetingStatus, error)
}

func (s recordingStub) ReadResult(ctx context.Context, id int64, op worker.Operation) (string, error) {
	return s.read(ctx, id, op)
}

func (s recordingStub) Start(ctx context.Context, id int64, op worker.Operation) (meetings.StartResult, error) {
	return s.start(ctx, id, op)
}

func (s recordingStub) Retry(ctx context.Context, id int64, op worker.Operation) (meetings.StartResult, error) {
	return s.retry(ctx, id, op)
}

func (s recordingStub) List(ctx context.Context) ([]meetings.MeetingListItem, error) {
	return s.list(ctx)
}

func (s recordingStub) Status(ctx context.Context, id int64) (meetings.MeetingStatus, error) {
	return s.status(ctx, id)
}

func (s recordingStub) OpenRecording(ctx context.Context, id int64) (io.ReadCloser, error) {
	return s.open(ctx, id)
}

func (s recordingStub) AcceptRecording(ctx context.Context, key string, src io.Reader) (int64, error) {
	return s.accept(ctx, key, src)
}

func requestAPI(h handlers, method, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.routes().ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w
}

func checkJSON(t *testing.T, w *httptest.ResponseRecorder, code int, want string) {
	t.Helper()
	if w.Code != code || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("HTTP %d, headers %v, body %q", w.Code, w.Header(), w.Body.String())
	}
	var actual, expected any
	if json.Unmarshal(w.Body.Bytes(), &actual) != nil || json.Unmarshal([]byte(want), &expected) != nil || !reflect.DeepEqual(actual, expected) {
		t.Fatalf("got %s, want %s", w.Body.String(), want)
	}
}

func TestInvalidMeetingID(t *testing.T) {
	for _, tc := range []struct{ method, path string }{
		{"GET", "/meetings/abc/status"},
		{"GET", "/meetings/0/summary"},
		{"POST", "/meetings/-1/transcribe"},
		{"GET", "/meetings/9223372036854775808/original"},
	} {
		checkJSON(t, requestAPI(handlers{}, tc.method, tc.path), 400, `{"error":"invalid_meeting_id"}`)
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
