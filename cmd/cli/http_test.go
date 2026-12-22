package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func checkCLIError(t *testing.T, output, code string) cliError {
	t.Helper()
	var failure cliError
	if json.Unmarshal([]byte(output), &failure) != nil || failure.Code != code ||
		failure.Message == "" || strings.Contains(output, "private") {
		t.Fatalf("expected a safe JSON error %q, got %s", code, output)
	}
	return failure
}

func TestTimeoutReadingBody(t *testing.T) {
	isolatedCLI(t)
	serveCLI(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	got := execute(t, 1, "--timeout", "100ms", "--json", "list")
	checkCLIError(t, got, "timeout")
}

func TestCLIResponseErrors(t *testing.T) {
	isolatedCLI(t)
	t.Setenv("MEETINGS_JSON", "true")
	for _, tc := range []struct {
		command    string
		status     int
		body, code string
	}{
		{"list", 500, "private details", "http_error"},
		{"list", 202, "[]", "http_error"},
		{"list", 200, "{", "invalid_response"},
		{"list", 200, "null", "invalid_response"},
		{"list", 200, "[{}]", "invalid_response"},
		{"status 1", 200, `{"meeting_id":1,"state":"uploaded","created_at":"2026-01-02T03:04:05Z"}`, "invalid_response"},
		{"get 2", 409, `{"error":"result_not_ready"}`, "result_not_ready"},
		{"summary 3", 404, `{"error":"meeting_not_found","detail":"private"}`, "meeting_not_found"},
		{"summary 4", 200, "<html>proxy</html>", "invalid_response"},
		{"summarize 31", 409, `{"error":"task_failed"}`, "task_failed"},
		{"summarize 31", 409, `{"error":"transcription_not_ready"}`, "transcription_not_ready"},
		{"retry 31 transcribe", 409, `{"error":"task_not_started"}`, "task_not_started"},
		{"transcribe 31", 503, `{"error":"provider_disabled"}`, "provider_disabled"},
		{"summarize 31", 200, `{"task_id":5}`, "invalid_response"},
		{"summarize 31", 200, `{}`, "invalid_response"},
		{"summarize 31", 202, `{"text":"a"}`, "invalid_response"},
		{"summarize 31", 202, `{"task_id":0}`, "invalid_response"},
		{"summarize 31", 202, `{"task_id":5,"text":"a"}`, "invalid_response"},
	} {
		t.Run(tc.command+"/"+tc.code, func(t *testing.T) {
			serveCLI(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			got := execute(t, 1, strings.Fields(tc.command)...)
			checkCLIError(t, got, tc.code)
		})
	}
}
