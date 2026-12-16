package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestStatus(t *testing.T) {
	isolatedCLI(t)
	const body = `{"meeting_id":12,"state":"failed","created_at":"2026-01-04T09:12:00Z","state_changed_at":"2026-01-05T09:13:00Z","error_message":"сбой","transcription":{"task_id":73,"state":"transcribed","state_changed_at":"2026-01-04T09:12:59Z"},"summary":{"state":"failed","error_message":"сбой","state_changed_at":null}}`
	serveCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/meetings/12/status" {
			t.Error(r.Method, r.URL)
		}
		fmt.Fprint(w, body)
	})
	text := execute(t, 0, "status", "12")
	for _, part := range []string{"12", "failed", "Расшифровка", "Задача №73", "transcribed", "Выжимка", "сбой"} {
		if !strings.Contains(text, part) {
			t.Errorf("missing %s in %s", part, text)
		}
	}
	for _, stamp := range []string{"2026-01-04T09:12:00Z", "2026-01-05T09:13:00Z", "2026-01-04T09:12:59Z"} {
		date, err := time.Parse(time.RFC3339, stamp)
		if err != nil || !strings.Contains(text, date.Local().Format(time.DateTime)) {
			t.Error(stamp, text)
		}
	}
	if got := execute(t, 0, "status", "12", "--json"); got != body+"\n" {
		t.Error(got)
	}
}

func TestStatusShowsActiveSummaryID(t *testing.T) {
	isolatedCLI(t)
	serveCLI(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"meeting_id":12,"state":"processing","created_at":"2026-01-04T09:12:00Z",
			"transcription":{"task_id":73,"state":"transcribed"},"summary":{"task_id":84,"state":"processing"}}`)
	})
	got := execute(t, 0, "status", "12")
	if !strings.Contains(got, "Расшифровка: transcribed · Задача №73") || !strings.Contains(got, "Выжимка: processing · Задача №84") {
		t.Fatal(got)
	}
}

func TestReadWholeText(t *testing.T) {
	for command, path := range map[string]string{"get": "transcript", "summary": "summary"} {
		t.Run(command, func(t *testing.T) {
			isolatedCLI(t)
			want := strings.Repeat("я", 100000) + "\nконец\t "
			serveCLI(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/meetings/9/"+path {
					t.Error(r.Method, r.URL)
				}
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				io.WriteString(w, want)
			})
			if got := execute(t, 0, command, "9"); got != want {
				t.Errorf("received %d bytes, want %d", len(got), len(want))
			}
			var result struct {
				Text string `json:"text"`
			}
			got := execute(t, 0, "--json", command, "9")
			if err := json.Unmarshal([]byte(got), &result); err != nil || result.Text != want {
				t.Errorf("incorrect JSON, error %v", err)
			}
		})
	}
}

func TestReadErrors(t *testing.T) {
	isolatedCLI(t)
	serveCLI(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/meetings/1/status":
			fmt.Fprint(w, "{}")
		case "/meetings/4/summary":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<html>proxy</html>")
		case "/meetings/2/transcript":
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"error":"result_not_ready"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"meeting_not_found","detail":"private"}`)
		}
	})
	for _, args := range [][]string{{"get"}, {"summary", "3", "4"}, {"get", "-1"}, {"status", "0"}, {"status", "1/foo"}, {"get", "9223372036854775808"}} {
		execute(t, 2, args...)
	}
	for _, tc := range []struct{ command, id, code string }{
		{"status", "1", "invalid_response"}, {"get", "2", "result_not_ready"}, {"summary", "3", "meeting_not_found"}, {"summary", "4", "invalid_response"},
	} {
		got := execute(t, 1, "--json", tc.command, tc.id)
		if !json.Valid([]byte(got)) || !strings.Contains(got, tc.code) || strings.Contains(got, "private") {
			t.Error(got)
		}
	}
}
