package gigachat

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"github.com/IvanSaratov/meeting-assistant/meetings/llm"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func testClient(t *testing.T, cfg Config, transport transportFunc) *Client {
	t.Helper()
	cfg.AuthorizationKey = "test-key"
	c, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = transport
	return c
}

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

const token = `{"access_token":"test-token"}`

type chatStep struct {
	instruction, input string
	reply              *http.Response
}

func chatAnswer(text string) *http.Response {
	content, _ := json.Marshal(text)
	return response(200, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":`+string(content)+`}}]}`)
}

func runChat(t *testing.T, cfg Config, text string, steps ...chatStep) (string, error) {
	t.Helper()
	scope := cfg.Scope
	if scope == "" {
		scope = "GIGACHAT_API_PERS"
	}
	authorized := false
	var client llm.Client = testClient(t, cfg, func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost || r.Header.Get("Accept") != "application/json" {
			t.Fatalf("unexpected %s request headers", r.Method)
		}
		if !authorized {
			if r.URL.String() != "https://ngw.devices.sberbank.ru:9443/api/v2/oauth" ||
				r.Header.Get("Authorization") != "Basic test-key" || r.PostFormValue("scope") != scope {
				t.Fatal("invalid OAuth request")
			}
			id, err := uuid.Parse(r.Header.Get("RqUID"))
			if err != nil || id.Version() != 4 {
				t.Fatal("expected a v4 request UUID")
			}
			authorized = true
			return tokenResponse("test-token", 30*time.Minute), nil
		}
		if len(steps) == 0 || r.URL.String() != "https://api.giga.chat/v1/chat/completions" ||
			r.Header.Get("Authorization") != "Bearer test-token" || r.Header.Get("Content-Type") != "application/json" {
			t.Fatalf("unexpected chat request to %s", r.URL)
		}
		type chatMessage struct{ Role, Content string }
		var body struct {
			Model       string
			Temperature *float64
			Messages    []chatMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.Model != "GigaChat-3-Ultra" || body.Temperature == nil || *body.Temperature != cfg.Temperature {
			t.Fatalf("expected GigaChat-3-Ultra with temperature %v", cfg.Temperature)
		}
		step := steps[0]
		steps = steps[1:]
		want := []chatMessage{{"system", strings.TrimSpace(step.instruction)}, {"user", step.input}}
		if !slices.Equal(body.Messages, want) {
			t.Fatalf("unexpected messages for input %.30q", step.input)
		}
		if step.reply.StatusCode == http.StatusUnauthorized && len(steps) > 0 {
			authorized = false
		}
		return step.reply, nil
	})
	got, err := client.Summarize(t.Context(), text)
	if !authorized || len(steps) != 0 {
		t.Fatalf("authorized=%t, %d chat requests missing", authorized, len(steps))
	}
	return got, err
}

func TestSummarize(t *testing.T) {
	const text = "В пятницу демонстрация.\nОльга проверит \"Каталог\"."
	got, err := runChat(t, Config{}, text, chatStep{prompt, text, chatAnswer(" Показ в пятницу.\n")})
	if err != nil || got != "Показ в пятницу." {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestSummarizeFailure(t *testing.T) {
	const oauth, chat = 1, 2
	for _, tc := range []struct {
		name   string
		step   int
		status int
		body   string
		want   error
	}{
		{"wrong key", oauth, 401, "test-key", llm.ErrAccessDenied},
		{"OAuth redirect", oauth, 302, "private", llm.ErrUnavailable},
		{"missing token", oauth, 200, `{}`, llm.ErrInvalidResponse},
		{"expired token", oauth, 200, `{"access_token":"expired","expires_at":1}`, llm.ErrInvalidResponse},
		{"chat redirect", chat, 307, "private", llm.ErrUnavailable},
		{"access denied", chat, 403, "test-token", llm.ErrAccessDenied},
		{"quota", chat, 402, "secret text", llm.ErrQuotaExceeded},
		{"too large", chat, 413, "secret text", llm.ErrInvalidRequest},
		{"invalid request", chat, 422, "secret text", llm.ErrInvalidRequest},
		{"server error", chat, 503, "secret text", llm.ErrUnavailable},
		{"invalid JSON", chat, 200, "secret text", llm.ErrInvalidResponse},
		{"missing choices", chat, 200, `{"choices":[]}`, llm.ErrInvalidResponse},
		{"wrong role", chat, 200, `{"choices":[{"finish_reason":"stop","message":{"role":"user","content":"private"}}]}`, llm.ErrInvalidResponse},
		{"empty summary", chat, 200, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":" "}}]}`, llm.ErrInvalidResponse},
		{"truncated", chat, 200, `{"choices":[{"finish_reason":"length","message":{"role":"assistant","content":"partial"}}]}`, llm.ErrInvalidResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply := response(tc.status, tc.body)
			if tc.status == 302 || tc.status == 307 {
				reply.Header = http.Header{"Location": {"https://example.org/other"}}
			}
			calls := 0
			c := testClient(t, Config{}, func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == tc.step {
					return reply, nil
				}
				return response(200, token), nil
			})
			got, err := c.Summarize(t.Context(), "secret text")
			if got != "" || err != tc.want || calls != tc.step {
				t.Fatalf("got %q, %v in %d calls; want only %v in %d calls", got, err, calls, tc.want, tc.step)
			}
		})
	}
}

func TestChatRetries(t *testing.T) {
	for _, tc := range []struct {
		name     string
		statuses []int
		wait     time.Duration
		want     string
		wantErr  error
	}{
		{"recovered", []int{429, 429, 200}, 3 * time.Second, "Итог", nil},
		{"exhausted", []int{429, 429, 429}, 3 * time.Second, "", llm.ErrRateLimited},
		{"after refresh", []int{401, 429, 200}, time.Second, "Итог", nil},
		{"new token rejected", []int{401, 401}, 0, "", llm.ErrAccessDenied},
		{"shared attempt limit", []int{429, 401, 429}, time.Second, "", llm.ErrRateLimited},
		{"last attempt unauthorized", []int{429, 429, 401}, 3 * time.Second, "", llm.ErrAccessDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var steps []chatStep
				for _, status := range tc.statuses {
					reply := response(status, "private")
					if status == 200 {
						reply = chatAnswer("Итог")
					}
					steps = append(steps, chatStep{prompt, "text", reply})
				}
				start := time.Now()
				got, err := runChat(t, Config{}, "text", steps...)
				if got != tc.want || err != tc.wantErr {
					t.Fatalf("got %q, %v; want %q, %v", got, err, tc.want, tc.wantErr)
				}
				if elapsed := time.Since(start); elapsed != tc.wait {
					t.Fatalf("waited %v, want %v", elapsed, tc.wait)
				}
			})
		})
	}
}

func TestChatRetryDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
		defer cancel()
		calls := 0
		c := testClient(t, Config{}, func(r *http.Request) (*http.Response, error) {
			if r.URL.String() == tokenURL {
				return tokenResponse("test-token", time.Hour), nil
			}
			calls++
			return response(429, "private"), nil
		})
		start := time.Now()
		_, err := c.Summarize(ctx, "text")
		if err != context.DeadlineExceeded || calls != 2 || time.Since(start) != 1500*time.Millisecond {
			t.Fatalf("got %d requests in %v, error %v", calls, time.Since(start), err)
		}
	})
}

func TestChatTransportFailure(t *testing.T) {
	calls := 0
	c := testClient(t, Config{}, func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == tokenURL {
			return tokenResponse("test-token", time.Hour), nil
		}
		calls++
		return nil, errors.New("test-key: private transport details")
	})
	if got, err := c.Summarize(t.Context(), "text"); got != "" || err != llm.ErrUnavailable || calls != 1 {
		t.Fatalf("unexpected response %q, %v after %d requests", got, err, calls)
	}
}

func TestCanceledRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	c := testClient(t, Config{}, func(r *http.Request) (*http.Response, error) {
		calls++
		cancel()
		return nil, r.Context().Err()
	})
	for range 2 {
		if got, err := c.Summarize(ctx, "text"); got != "" || !errors.Is(err, context.Canceled) || calls != 1 {
			t.Fatalf("got %q, %v in %d calls; want cancellation", got, err, calls)
		}
	}
}

func TestInvalidConfig(t *testing.T) {
	if c, err := NewClient(Config{}); c != nil || !errors.Is(err, llm.ErrAccessDenied) {
		t.Fatalf("expected access denied for a missing key, got %v", err)
	}
	cfg := Config{AuthorizationKey: "test-key", RootCAPEM: []byte("bad certificate")}
	if c, err := NewClient(cfg); c != nil || err == nil || strings.Contains(err.Error(), cfg.AuthorizationKey) {
		t.Fatal("invalid certificate must fail without exposing the key")
	}
}

func TestInvalidParameters(t *testing.T) {
	for _, tc := range []struct {
		cfg  Config
		want error
	}{
		{Config{Scope: "GIGACHAT_API_PERS&other=value"}, ErrInvalidScope},
		{Config{Temperature: -1}, ErrInvalidTemperature},
		{Config{Temperature: 2.1}, ErrInvalidTemperature},
		{Config{Temperature: math.NaN()}, ErrInvalidTemperature},
		{Config{PartBytes: 1023}, ErrInvalidPartBytes},
	} {
		tc.cfg.AuthorizationKey = "test-key"
		if c, err := NewClient(tc.cfg); c != nil || !errors.Is(err, tc.want) {
			t.Fatalf("got %v, want %v", err, tc.want)
		}
	}
}
