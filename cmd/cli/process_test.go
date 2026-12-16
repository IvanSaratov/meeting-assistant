package main

import (
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestProcessingCommands(t *testing.T) {
	isolatedCLI(t)
	const task = `{"task_id":512}`
	const result = `{"text":"a\nb"}`
	for _, tc := range []struct {
		command, path string
		status        int
		body, want    string
	}{
		{"--json transcribe 31", "transcribe", 202, task, task + "\n"},
		{"--json summarize 31", "summarize", 202, task, task + "\n"},
		{"--json retry 31 transcribe", "transcribe/retry", 202, task, task + "\n"},
		{"--json retry 31 summarize", "summarize/retry", 202, task, task + "\n"},
		{"transcribe 31", "transcribe", 202, task, "ID задачи: 512\nПроверить состояние: meetings status 31\n"},
		{"transcribe 31", "transcribe", 200, result, "a\nb"},
		{"--json transcribe 31", "transcribe", 200, result, result + "\n"},
	} {
		t.Run(fmt.Sprintf("%s/%d", tc.command, tc.status), func(t *testing.T) {
			var sent atomic.Bool
			serveCLI(t, func(w http.ResponseWriter, r *http.Request) {
				if sent.Swap(true) {
					t.Error("duplicate processing request")
				}
				if r.URL.Path != "/meetings/31/"+tc.path || r.Method != "POST" || r.ContentLength != 0 {
					t.Error(r.Method, r.URL)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			if got := execute(t, 0, strings.Fields(tc.command)...); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
