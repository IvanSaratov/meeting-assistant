package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestProcessingCommands(t *testing.T) {
	for _, tc := range []struct {
		args []string
		path string
	}{
		{[]string{"transcribe", "31"}, "transcribe"},
		{[]string{"summarize", "31"}, "summarize"},
		{[]string{"retry", "31", "transcribe"}, "transcribe/retry"},
		{[]string{"retry", "31", "summarize"}, "summarize/retry"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			isolatedCLI(t)
			var calls atomic.Int32
			serveCLI(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/meetings/31/"+tc.path || r.Method != "POST" || r.ContentLength != 0 {
					t.Error(r.Method, r.URL)
				}
				w.Header().Set("Content-Type", "application/json")
				if calls.Add(1) <= 2 {
					w.WriteHeader(http.StatusAccepted)
					fmt.Fprint(w, `{"task_id":512}`)
					return
				}
				fmt.Fprint(w, `{"text":"a\nb"}`)
			})
			asJSON := append([]string{"--json"}, tc.args...)
			if got := execute(t, 0, asJSON...); got != "{\"task_id\":512}\n" || calls.Load() != 1 {
				t.Fatal(got, calls.Load())
			}
			if got := execute(t, 0, tc.args...); !strings.Contains(got, "512") {
				t.Fatal(got)
			}
			if got := execute(t, 0, tc.args...); got != "a\nb" {
				t.Fatal(got)
			}
			if got := execute(t, 0, asJSON...); got != "{\"text\":\"a\\nb\"}\n" || calls.Load() != 4 {
				t.Fatal(got)
			}
		})
	}
}

func TestProcessingErrors(t *testing.T) {
	isolatedCLI(t)
	for _, args := range [][]string{{"transcribe"}, {"summarize", "0"}, {"retry", "31"}, {"retry", "31", "other"}, {"retry", "1", "summarize", "extra"}} {
		execute(t, 2, args...)
	}
	for _, tc := range []struct {
		status     int
		body, code string
	}{
		{409, `{"error":"task_failed"}`, "task_failed"},
		{409, `{"error":"transcription_not_ready"}`, "transcription_not_ready"},
		{409, `{"error":"task_not_started"}`, "task_not_started"},
		{503, `{"error":"provider_disabled"}`, "provider_disabled"},
		{200, `{"task_id":5}`, "invalid_response"},
		{202, `{"text":"a"}`, "invalid_response"},
		{202, `{"task_id":0}`, "invalid_response"},
		{202, `{"task_id":5,"text":"a"}`, "invalid_response"},
		{200, `{}`, "invalid_response"},
	} {
		serveCLI(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			fmt.Fprint(w, tc.body)
		})
		got := execute(t, 1, "--json", "summarize", "31")
		if !json.Valid([]byte(got)) || !strings.Contains(got, tc.code) {
			t.Error(got)
		}
	}
}
