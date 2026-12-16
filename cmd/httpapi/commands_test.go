package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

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
