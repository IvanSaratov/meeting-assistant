package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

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

func TestMeetingListAndStatus(t *testing.T) {
	created := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	changed := created.Add(time.Hour)
	status := meetings.MeetingStatus{
		MeetingID: 42, State: meetings.StateFailed, CreatedAt: created, StateChangedAt: changed,
		ErrorMessage:  "Сбой выжимки",
		Transcription: meetings.OperationStatus{State: meetings.StateTranscribed},
		Summary:       meetings.OperationStatus{TaskID: 21, State: meetings.StateFailed, StateChangedAt: changed, ErrorMessage: "Сбой выжимки"},
	}
	h := handlers{recordings: recordingStub{
		list: func(context.Context) ([]meetings.MeetingListItem, error) {
			return []meetings.MeetingListItem{{MeetingStatus: status, Description: "Договорились о сроках"}}, nil
		},
		status: func(_ context.Context, id int64) (meetings.MeetingStatus, error) {
			if id != 42 {
				return meetings.MeetingStatus{}, fmt.Errorf("private: %w", storage.ErrMeetingNotFound)
			}
			return status, nil
		},
	}}
	const fields = `"meeting_id":42,"state":"failed","created_at":"2026-01-01T10:00:00Z",
		"state_changed_at":"2026-01-01T11:00:00Z","error_message":"Сбой выжимки",
		"transcription":{"state":"transcribed","state_changed_at":null},
		"summary":{"task_id":21,"state":"failed","state_changed_at":"2026-01-01T11:00:00Z","error_message":"Сбой выжимки"}`
	checkJSON(t, requestAPI(h, "GET", "/meetings"), 200, `[{`+fields+`,"description":"Договорились о сроках"}]`)
	checkJSON(t, requestAPI(h, "GET", "/meetings/42/status"), 200, "{"+fields+"}")
	checkJSON(t, requestAPI(h, "GET", "/meetings/1/status"), 404, `{"error":"meeting_not_found"}`)

	status.State, status.ErrorMessage = meetings.StateProcessing, ""
	status.Transcription.TaskID = 17
	status.Summary = meetings.OperationStatus{TaskID: 21, State: meetings.StateProcessing, StateChangedAt: changed}
	checkJSON(t, requestAPI(h, "GET", "/meetings/42/status"), 200, `{
		"meeting_id":42,"state":"processing","created_at":"2026-01-01T10:00:00Z",
		"state_changed_at":"2026-01-01T11:00:00Z",
		"transcription":{"task_id":17,"state":"transcribed","state_changed_at":null},
		"summary":{"task_id":21,"state":"processing","state_changed_at":"2026-01-01T11:00:00Z"}}`)
}

func TestMeetingListEmptyAndErrors(t *testing.T) {
	h := handlers{recordings: recordingStub{list: func(context.Context) ([]meetings.MeetingListItem, error) {
		return nil, nil
	}}}
	checkJSON(t, requestAPI(h, "GET", "/meetings"), 200, "[]")
	failure := errors.New("private database details")
	h.recordings = recordingStub{
		list:   func(context.Context) ([]meetings.MeetingListItem, error) { return nil, failure },
		status: func(context.Context, int64) (meetings.MeetingStatus, error) { return meetings.MeetingStatus{}, failure },
	}
	for _, path := range []string{"/meetings", "/meetings/1/status"} {
		checkJSON(t, requestAPI(h, "GET", path), 500, `{"error":"internal_error"}`)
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
