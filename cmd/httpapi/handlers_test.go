package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/waveform"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

func TestWaveformHTTP(t *testing.T) {
	for _, tc := range []struct {
		state string
		data  waveform.Data
		err   error
		code  int
		want  string
	}{
		{"ready", waveform.Data{DurationMS: 30, Peaks: []byte{0, 255, 128}}, nil, 200, `{"state":"ready","duration_ms":30,"peaks":"AP+A"}`},
		{"pending", waveform.Data{}, nil, 200, `{"state":"pending"}`},
		{"unavailable", waveform.Data{}, nil, 200, `{"state":"unavailable"}`},
		{"", waveform.Data{}, storage.ErrMeetingNotFound, 404, `{"error":"meeting_not_found"}`},
		{"", waveform.Data{}, storage.ErrDatabaseUnavailable, 503, `{"error":"database_unavailable"}`},
	} {
		h := handlers{readWaveform: func(ctx context.Context, id int64) (string, waveform.Data, error) {
			if id != 42 {
				t.Fatalf("unexpected meeting ID %d", id)
			}
			return tc.state, tc.data, tc.err
		}}
		checkJSON(t, requestAPI(h, "GET", "/meetings/42/waveform"), tc.code, tc.want)
	}
}

func TestUploadStreamsRecording(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body := []byte{0, 0xff, '\r', '\n', 1}
	req := httptest.NewRequest(http.MethodPost, "/meetings", bytes.NewReader(body)).WithContext(ctx)
	req.Header.Set("Idempotency-Key", "delivery-1")
	service := recordingStub{accept: func(gotCtx context.Context, key string, src io.Reader) (int64, error) {
		if gotCtx != ctx || key != "delivery-1" || src != req.Body {
			t.Fatal("expected the request context, delivery key and original stream")
		}
		got, err := io.ReadAll(src)
		if err != nil || !bytes.Equal(got, body) {
			t.Fatalf("received %x, %v; want %x", got, err, body)
		}
		return 42, nil
	}}

	w := httptest.NewRecorder()
	handlers{recordings: service}.routes().ServeHTTP(w, req)
	checkJSON(t, w, http.StatusOK, `{"meeting_id":42}`)
}

func TestUploadRequiresOneDeliveryKey(t *testing.T) {
	for _, keys := range [][]string{nil, {"   "}, {"first", "second"}} {
		req := httptest.NewRequest(http.MethodPost, "/meetings", strings.NewReader("recording"))
		for _, key := range keys {
			req.Header.Add("Idempotency-Key", key)
		}
		w := httptest.NewRecorder()
		handlers{}.routes().ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Errorf("keys %q: status = %d, want 400", keys, w.Code)
		}
	}
}

func TestUploadHandlesErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{meetings.ErrRecordingEmpty, http.StatusBadRequest},
		{meetings.ErrRecordingTooLarge, http.StatusRequestEntityTooLarge},
		{storage.ErrFileConflict, http.StatusConflict},
		{errors.New("database unavailable"), http.StatusInternalServerError},
	} {
		service := recordingStub{accept: func(context.Context, string, io.Reader) (int64, error) {
			return 0, fmt.Errorf("private: %w", tc.err)
		}}
		req := httptest.NewRequest(http.MethodPost, "/meetings", nil)
		req.Header.Set("Idempotency-Key", "delivery-1")
		w := httptest.NewRecorder()
		handlers{recordings: service}.routes().ServeHTTP(w, req)
		if w.Code != tc.status || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("%v: status = %d, headers = %v, body = %q", tc.err, w.Code, w.Header(), w.Body.String())
		}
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

func TestRejectedCommandLog(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	logger, err := newLogger(&logs, "warn")
	if err != nil {
		t.Fatal(err)
	}
	slog.SetDefault(logger)
	t.Cleanup(func() { slog.SetDefault(previous) })
	h := handlers{recordings: recordingStub{start: func(context.Context, int64, worker.Operation) (meetings.StartResult, error) {
		return meetings.StartResult{}, fmt.Errorf("private: %w", meetings.ErrProviderDisabled)
	}}}
	req := httptest.NewRequest("POST", "/meetings/7/transcribe?secret=private", strings.NewReader("private"))
	req.Header.Set("Idempotency-Key", "private")
	h.routes().ServeHTTP(httptest.NewRecorder(), req)
	if strings.Contains(logs.String(), "private") {
		t.Fatal("request or error details in log")
	}
	for _, field := range []string{`"meeting_id":7`, `"operation":"transcribe"`, `"reason":"provider_disabled"`} {
		if !strings.Contains(logs.String(), field) {
			t.Errorf("missing %s in rejection log", field)
		}
	}
}

func TestMeetingCommands(t *testing.T) {
	for _, op := range []worker.Operation{worker.OperationTranscribe, worker.OperationSummarize} {
		for _, retry := range []bool{false, true} {
			path := "/meetings/7/" + string(op)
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
	if w := requestAPI(handlers{}, "POST", "/meetings/7/unknown"); w.Code != 404 {
		t.Fatalf("unknown operation: %d", w.Code)
	}
}

type originalStream struct {
	io.Reader
	closed bool
}

func (s *originalStream) Close() error {
	s.closed = true
	return nil
}

func TestOriginalDownloadsExactBytes(t *testing.T) {
	want := []byte{0, 0xff, '\r', '\n', 1}
	stream := &originalStream{Reader: bytes.NewReader(want)}
	h := handlers{recordings: recordingStub{open: func(ctx context.Context, id int64) (io.ReadCloser, error) {
		if id != 42 {
			return nil, storage.ErrFileNotFound
		}
		return stream, nil
	}}}
	w := requestAPI(h, "GET", "/meetings/42/original")
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), want) || !stream.closed {
		t.Fatalf("status = %d, body = %x, closed = %v", w.Code, w.Body.Bytes(), stream.closed)
	}
	if got := w.Header().Get("Content-Type"); got != "application/octet-stream" {
		t.Errorf("Content-Type = %q", got)
	}
	disposition, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
	if err != nil || disposition != "attachment" || params["filename"] == "" {
		t.Errorf("Content-Disposition = %q", w.Header().Get("Content-Disposition"))
	}
}

func TestOriginalHandlesOpenErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{fmt.Errorf("private: %w", storage.ErrFileNotFound), http.StatusNotFound},
		{errors.New("private"), http.StatusInternalServerError},
	} {
		h := handlers{recordings: recordingStub{open: func(context.Context, int64) (io.ReadCloser, error) {
			return nil, tc.err
		}}}
		w := requestAPI(h, "GET", "/meetings/42/original")
		if w.Code != tc.status || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("%v: status = %d, body = %q", tc.err, w.Code, w.Body.String())
		}
	}
}

func TestOriginalAbortsTruncatedDownload(t *testing.T) {
	stream := &originalStream{Reader: io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(io.ErrUnexpectedEOF))}
	h := handlers{recordings: recordingStub{open: func(context.Context, int64) (io.ReadCloser, error) {
		return stream, nil
	}}}
	defer func() {
		if r := recover(); r != http.ErrAbortHandler || !stream.closed {
			t.Fatalf("panic = %v, closed = %v", r, stream.closed)
		}
	}()
	requestAPI(h, "GET", "/meetings/42/original")
}

func TestOriginalOnlyOpensForGet(t *testing.T) {
	for _, tc := range []struct{ method, path string }{
		{http.MethodHead, "/meetings/42/original"},
		{http.MethodPost, "/meetings/42/original"},
		{http.MethodHead, "/meetings/abc/original"},
	} {
		w := requestAPI(handlers{}, tc.method, tc.path)
		if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != http.MethodGet {
			t.Fatalf("%s: status = %d, Allow = %q", tc.method, w.Code, w.Header().Get("Allow"))
		}
	}
}
