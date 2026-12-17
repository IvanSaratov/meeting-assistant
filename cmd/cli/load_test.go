package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func recordingFile(t *testing.T) string {
	t.Helper()
	name := "test file"
	if err := os.WriteFile(name, []byte{1, 2, 3}, 0600); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestLoadLostResponse(t *testing.T) {
	isolatedCLI(t)
	path := recordingFile(t)
	keys := make(chan string, 3)
	var calls atomic.Int32
	serveCLI(t, func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil || r.Method != "POST" || r.URL.Path != "/meetings" || r.ContentLength != 3 || string(data) != "\x01\x02\x03" {
			t.Errorf("invalid upload %v %q %v", r.URL, data, err)
		}
		keys <- r.Header.Get("Idempotency-Key")
		if calls.Add(1) == 1 {
			w.Header().Set("Content-Length", "200")
		}
		fmt.Fprint(w, `{"meeting_id":123}`)
	})
	var result struct {
		ID  int64  `json:"meeting_id"`
		Key string `json:"key"`
	}
	raw := execute(t, 0, "load", "--json", path)
	if err := json.Unmarshal([]byte(raw), &result); err != nil || result.ID != 123 || result.Key == "" || calls.Load() != 2 || <-keys != result.Key || <-keys != result.Key {
		t.Fatalf("lost response: %s (%d requests)", raw, calls.Load())
	}
	if got := execute(t, 0, "load", "--key", result.Key, path); !strings.Contains(got, "123") || !strings.Contains(got, result.Key) || calls.Load() != 3 || <-keys != result.Key {
		t.Fatal(got)
	}
}

func TestUploadRetries(t *testing.T) {
	isolatedCLI(t)
	path := recordingFile(t)
	var calls atomic.Int32
	serveCLI(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Idempotency-Key") != "same" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected upload headers")
		}
		w.Header().Set("Content-Length", "200")
		fmt.Fprint(w, "{")
	})
	check := func(want int32, flags ...string) {
		t.Helper()
		before := calls.Load()
		args := append(flags, "load", "--key", "same", path)
		got := execute(t, 1, args...)
		if n := calls.Load() - before; n != want || strings.Contains(got, "sensitive") {
			t.Fatalf("%v: %d requests, want %d, got %s", args, n, want, got)
		}
	}
	cfg := `{"upload_retries":0,"gigachat_authorization_key":"sensitive"}`
	if err := os.WriteFile("options.json", []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEETINGS_CONFIG", "options.json")
	check(1)
	if err := os.WriteFile(".env", []byte("MEETINGS_UPLOAD_RETRIES=2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	check(3)
	t.Setenv("MEETINGS_UPLOAD_RETRIES", "10")
	check(11)
	check(1, "--upload-retries", "0")
}

func TestLoadErrors(t *testing.T) {
	isolatedCLI(t)
	path := recordingFile(t)
	var calls atomic.Int32
	serveCLI(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Length", "200")
		fmt.Fprint(w, "{")
	})
	execute(t, 2, "load")
	execute(t, 2, "load", "--key", "a\nb", path)
	execute(t, 2, "load", "--key", "\xff", path)
	execute(t, 1, "load", "does not exist")
	execute(t, 1, "load", ".")
	if calls.Load() != 0 {
		t.Fatal("unexpected upload")
	}
	var failure cliError
	got := execute(t, 1, "load", "--json", path)
	if err := json.Unmarshal([]byte(got), &failure); err != nil || failure.Code != "network" || failure.Key == "" || calls.Load() != 2 {
		t.Fatal(got)
	}
}

func TestLoadResponseErrors(t *testing.T) {
	isolatedCLI(t)
	path := recordingFile(t)
	for _, tc := range []struct {
		status     int
		body, code string
	}{
		{400, "private", "invalid_upload"},
		{409, "private", "key_conflict"},
		{413, "private", "file_too_large"},
		{503, `{"error":"database_unavailable","detail":"private"}`, "database_unavailable"},
		{202, `{"meeting_id":1}`, "http_error"},
		{200, `{"meeting_id":0}`, "invalid_response"},
		{200, `{"private"`, "invalid_response"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			var calls atomic.Int32
			serveCLI(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			got := execute(t, 1, "load", "--json", "--key", "same", path)
			var failure cliError
			if json.Unmarshal([]byte(got), &failure) != nil || failure.Code != tc.code || failure.Key != "same" ||
				failure.Message == "" || strings.Contains(got, "private") || calls.Load() != 1 {
				t.Fatalf("got %s after %d requests", got, calls.Load())
			}
		})
	}
}
