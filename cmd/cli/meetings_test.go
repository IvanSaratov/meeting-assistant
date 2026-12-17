package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestList(t *testing.T) {
	isolatedCLI(t)
	const body = `[{"meeting_id":92,"state":"uploaded","created_at":"2026-01-02T03:04:05Z","description":"Проверка","extra":123}]`
	serveCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/meetings" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		fmt.Fprint(w, body)
	})
	text := execute(t, 0, "list")
	date := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).Local().Format(time.DateOnly)
	for _, field := range []string{"92", date, "uploaded", "Проверка"} {
		if !strings.Contains(text, field) {
			t.Errorf("missing %s in %q", field, text)
		}
	}
	for _, args := range [][]string{{"--json", "list"}, {"list", "--json"}} {
		if got := execute(t, 0, args...); got != body+"\n" {
			t.Errorf("%v: %s", args, got)
		}
	}
}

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
