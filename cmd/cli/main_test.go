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
	"time"
)

func isolatedCLI(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	for _, name := range []string{"MEETINGS_URL", "MEETINGS_JSON", "MEETINGS_TIMEOUT", "MEETINGS_CONFIG"} {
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

func serveCLI(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	t.Setenv("MEETINGS_URL", server.URL)
	return server.URL
}

func TestList(t *testing.T) {
	isolatedCLI(t)
	const body = `[{"meeting_id":92,"state":"uploaded","created_at":"2026-01-02T03:04:05Z","description":"Проверка"}]`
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
		var result []struct {
			ID int64 `json:"meeting_id"`
		}
		if err := json.Unmarshal([]byte(execute(t, 0, args...)), &result); err != nil || len(result) != 1 || result[0].ID != 92 {
			t.Fatalf("unexpected list %v, %v", result, err)
		}
	}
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
	if err := os.WriteFile("options.json", []byte(fmt.Sprintf(`{"url":%q,"json":true,"timeout":"3s"}`, url)), 0600); err != nil {
		t.Fatal(err)
	}
	if got := execute(t, 0, "list", "--config", "options.json"); got != "[]\n" {
		t.Fatal(got)
	}
	if err := os.WriteFile(".env", []byte("MEETINGS_CONFIG=options.json\nMEETINGS_URL="+url+"\nMEETINGS_JSON=false\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := execute(t, 0, "list"); !strings.Contains(got, "нет") {
		t.Fatal(got)
	}
	t.Setenv("MEETINGS_JSON", "true")
	if got := execute(t, 0, "list"); got != "[]\n" {
		t.Fatal(got)
	}
	t.Setenv("MEETINGS_URL", "invalid")
	if got := execute(t, 0, "--url", url, "list", "--json=false"); !strings.Contains(got, "нет") {
		t.Fatal(got)
	}
}

func TestFlagsOverrideInvalidEnvironment(t *testing.T) {
	isolatedCLI(t)
	serveCLI(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "[]") })
	t.Setenv("MEETINGS_TIMEOUT", "bad")
	t.Setenv("MEETINGS_JSON", "bad")
	if got := execute(t, 0, "list", "--timeout", "3s", "--json"); got != "[]\n" {
		t.Fatal(got)
	}
	if got := execute(t, 2, "list", "--json"); !json.Valid([]byte(got)) || !strings.Contains(got, "--timeout") {
		t.Fatal(got)
	}
	execute(t, 2, "list", "--timeout", "1s")
}

func TestTimeoutReadingBody(t *testing.T) {
	isolatedCLI(t)
	serveCLI(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	if got := execute(t, 1, "list", "--timeout", "100ms", "--json"); !strings.Contains(got, `"error":"timeout"`) {
		t.Fatal(got)
	}
}

func TestJSONEnvironmentOnUsageErrors(t *testing.T) {
	isolatedCLI(t)
	t.Setenv("MEETINGS_JSON", "true")
	for _, args := range [][]string{{"--bad"}, {"list", "--bad"}, {"list", "--config", "missing.json"}} {
		if got := execute(t, 2, args...); !json.Valid([]byte(got)) {
			t.Errorf("%v: %s", args, got)
		}
	}
	if got := execute(t, 2, "list", "--json=false", "--bad"); json.Valid([]byte(got)) {
		t.Fatal(got)
	}
}

func TestInvalidDotEnv(t *testing.T) {
	isolatedCLI(t)
	if err := os.WriteFile(".env", []byte("broken@=sensitive"), 0600); err != nil {
		t.Fatal(err)
	}
	got := execute(t, 2, "list", "--json")
	if !json.Valid([]byte(got)) || strings.Contains(got, "sensitive") {
		t.Fatal(got)
	}
	execute(t, 0, "--help")
}

func TestCLIUsageErrors(t *testing.T) {
	isolatedCLI(t)
	if help := execute(t, 0, "--help"); !strings.Contains(help, "list") || !strings.Contains(help, "MEETINGS_URL") {
		t.Fatal(help)
	}
	for _, args := range [][]string{{"missing"}, {"list", "extra"}, {"list", "--bad"}, {"--url", "file:///a", "list"}, {"list", "--timeout", "0s"}, {"list", "--config", "missing.json"}} {
		if err := execute(t, 2, append([]string{"--json"}, args...)...); !json.Valid([]byte(err)) || !strings.Contains(err, "error") {
			t.Errorf("%v: %s", args, err)
		}
	}
}

func TestListErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{{500, "private details"}, {200, "{"}, {200, "null"}, {200, "[{}]"}} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			isolatedCLI(t)
			serveCLI(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.status); fmt.Fprint(w, tc.body) })
			err := execute(t, 1, "list", "--json")
			if !json.Valid([]byte(err)) || strings.Contains(err, "private") {
				t.Fatal(err)
			}
		})
	}
}
