package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func isolatedCLI(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	for _, name := range []string{"MEETINGS_URL", "MEETINGS_JSON", "MEETINGS_TIMEOUT", "MEETINGS_UPLOAD_RETRIES"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
}

func execute(t *testing.T, want int, args ...string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	code := run(context.Background(), append([]string{"meetings"}, args...), &out, &errOut)
	if code != want || want == 0 && errOut.Len() != 0 || want != 0 && out.Len() != 0 {
		t.Fatalf("%v: code %d, stdout %q, stderr %q", args, code, out.String(), errOut.String())
	}
	if code != 0 {
		return errOut.String()
	}
	return out.String()
}

func serveCLI(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	t.Setenv("MEETINGS_URL", server.URL)
}

func TestSettingsPriority(t *testing.T) {
	isolatedCLI(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/meetings" {
			t.Errorf("path %s", r.URL.Path)
		}
		fmt.Fprint(w, "[]")
	}))
	defer server.Close()
	url := server.URL + "/api/"
	if err := os.WriteFile(".env", []byte("broken@=sensitive"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEETINGS_CONFIG", "missing.json")
	t.Setenv("MEETINGS_URL", url)
	t.Setenv("MEETINGS_JSON", "true")
	if got := execute(t, 0, "list"); got != "[]\n" {
		t.Fatal(got)
	}
	t.Setenv("MEETINGS_URL", "invalid")
	if got := execute(t, 0, "--url", url, "--json=false", "list"); !strings.Contains(got, "нет") {
		t.Fatal(got)
	}
}

func TestFlagsOverrideInvalidEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name string
		flag string
	}{
		{"MEETINGS_TIMEOUT", "--timeout=5s"},
		{"MEETINGS_UPLOAD_RETRIES", "--upload-retries=0"},
		{"MEETINGS_JSON", "--json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolatedCLI(t)
			serveCLI(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "[]") })
			t.Setenv("MEETINGS_JSON", "true")
			t.Setenv(tc.name, "sensitive")
			got := execute(t, 2, "list")
			if strings.Contains(got, "sensitive") || !strings.Contains(got, tc.name) {
				t.Fatal(got)
			}
			if got := execute(t, 0, tc.flag, "list"); got != "[]\n" {
				t.Fatal(got)
			}
		})
	}
}

func TestCLIUsageErrors(t *testing.T) {
	isolatedCLI(t)
	if help := execute(t, 0, "--help"); !strings.Contains(help, "list") || !strings.Contains(help, "MEETINGS_URL") {
		t.Fatal(help)
	}
	serveCLI(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected HTTP request") })
	addr := os.Getenv("MEETINGS_URL")
	t.Setenv("MEETINGS_JSON", "true")
	for _, args := range [][]string{
		{"missing"}, {"help", "missing"}, {"--bad"}, {"list", "extra"}, {"list", "--bad"}, {"--config", "missing.json", "list"},
		{"list", "--json"}, {"status", "1", "--json"}, {"list", "--timeout", "1s"}, {"list", "--url", addr},
		{"load", "--upload-retries", "0", "recording.mp3"}, {"--key", "same", "load", "recording.mp3"},
		{"--url", "file:///a", "list"}, {"--url", addr + "#", "list"}, {"--timeout", "0s", "list"},
		{"--upload-retries", "-1", "list"}, {"--upload-retries", "11", "list"}, {"--json=sensitive", "list"},
		{"get"}, {"summary", "3", "4"}, {"get", "-1"}, {"status", "0"}, {"status", "1/foo"}, {"get", "9223372036854775808"},
		{"transcribe"}, {"summarize", "0"}, {"retry", "31"}, {"retry", "31", "other"}, {"retry", "1", "summarize", "extra"},
	} {
		got := execute(t, 2, args...)
		var result cliError
		if json.Unmarshal([]byte(got), &result) != nil || result.Code != "usage" || strings.Contains(got, "sensitive") {
			t.Errorf("%v: %s", args, got)
		}
	}
	if got := execute(t, 2, "--json=false", "--bad"); json.Valid([]byte(got)) {
		t.Fatal(got)
	}
}

func TestInvalidFlagOutputFormat(t *testing.T) {
	isolatedCLI(t)
	for _, flag := range []string{"--timeout", "--upload-retries"} {
		got := execute(t, 2, flag, "sensitive", "--json", "list")
		if !json.Valid([]byte(got)) || !strings.Contains(got, flag) || strings.Contains(got, "sensitive") {
			t.Error(got)
		}
	}
}
