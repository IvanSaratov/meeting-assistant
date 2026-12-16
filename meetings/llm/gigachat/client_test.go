package gigachat

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/IvanSaratov/meeting-assistant/meetings/llm"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func testClient(t *testing.T, transport transportFunc) *Client {
	t.Helper()
	c, err := NewClient(Config{AuthorizationKey: "test-key"})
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

func TestSummarize(t *testing.T) {
	const text = "В пятницу демонстрация.\nОльга проверит \"Каталог\"."
	calls := 0
	var client llm.Client = testClient(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != http.MethodPost || r.Header.Get("Accept") != "application/json" {
			t.Fatalf("unexpected %s request headers", r.Method)
		}
		switch calls {
		case 1:
			if r.URL.String() != "https://ngw.devices.sberbank.ru:9443/api/v2/oauth" ||
				r.Header.Get("Authorization") != "Basic test-key" || r.PostFormValue("scope") != "GIGACHAT_API_PERS" {
				t.Fatal("invalid OAuth request")
			}
			id, err := uuid.Parse(r.Header.Get("RqUID"))
			if err != nil || id.Version() != 4 {
				t.Fatal("expected a v4 request UUID")
			}
			return response(200, token), nil
		case 2:
			if r.URL.String() != "https://api.giga.chat/v1/chat/completions" ||
				r.Header.Get("Authorization") != "Bearer test-token" || r.Header.Get("Content-Type") != "application/json" {
				t.Fatal("invalid chat request")
			}
			var body struct {
				Model       string
				Temperature *float64
				Messages    []struct{ Role, Content string }
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body.Model != "GigaChat-3-Ultra" || len(body.Messages) != 2 ||
				body.Temperature == nil || *body.Temperature != 0 ||
				body.Messages[0].Role != "system" || !strings.Contains(body.Messages[0].Content, "договорённост") ||
				!strings.Contains(body.Messages[0].Content, "до 60 слов") ||
				!strings.Contains(body.Messages[0].Content, "до 180 слов") ||
				!strings.Contains(body.Messages[0].Content, "Если договорённостей нет") ||
				!strings.Contains(body.Messages[0].Content, "одним предложением") ||
				!strings.Contains(body.Messages[0].Content, "явно названные условия вместе с их последствиями") ||
				!strings.Contains(body.Messages[0].Content, "Не добавляй") ||
				body.Messages[1].Role != "user" || body.Messages[1].Content != text {
				t.Fatalf("unexpected chat request: %+v", body)
			}
			return response(200, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":" Показ в пятницу.\n"}}]}`), nil
		default:
			t.Fatal("unexpected repeat request")
			return nil, nil
		}
	})
	got, err := client.Summarize(context.Background(), text)
	if err != nil || got != "Показ в пятницу." || calls != 2 {
		t.Fatalf("got %q, %v in %d requests", got, err, calls)
	}
}

func TestSummarizeFailure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		step   int
		status int
		body   string
		want   error
	}{
		{"wrong key", 1, 401, "test-key", llm.ErrAccessDenied},
		{"missing token", 1, 200, `{}`, llm.ErrInvalidResponse},
		{"access denied", 2, 403, "test-token", llm.ErrAccessDenied},
		{"quota", 2, 402, "secret text", llm.ErrQuotaExceeded},
		{"too large", 2, 413, "secret text", llm.ErrInvalidRequest},
		{"invalid request", 2, 422, "secret text", llm.ErrInvalidRequest},
		{"rate limit", 2, 429, "secret text", llm.ErrRateLimited},
		{"server error", 2, 503, "secret text", llm.ErrUnavailable},
		{"invalid JSON", 2, 200, "secret text", llm.ErrInvalidResponse},
		{"missing choices", 2, 200, `{"choices":[]}`, llm.ErrInvalidResponse},
		{"wrong role", 2, 200, `{"choices":[{"finish_reason":"stop","message":{"role":"user","content":"private"}}]}`, llm.ErrInvalidResponse},
		{"empty summary", 2, 200, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":" "}}]}`, llm.ErrInvalidResponse},
		{"truncated", 2, 200, `{"choices":[{"finish_reason":"length","message":{"role":"assistant","content":"partial"}}]}`, llm.ErrInvalidResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := testClient(t, func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == tc.step {
					return response(tc.status, tc.body), nil
				}
				return response(200, token), nil
			})
			got, err := c.Summarize(context.Background(), "secret text")
			if got != "" || err != tc.want || calls != tc.step {
				t.Fatalf("got %q, %v in %d calls; want only %v in %d calls", got, err, calls, tc.want, tc.step)
			}
		})
	}
}

func TestNoRedirect(t *testing.T) {
	calls := 0
	c := testClient(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return response(200, token), nil
		}
		if calls > 2 {
			t.Fatal("sent transcript to redirect target")
		}
		redirect := response(http.StatusTemporaryRedirect, "")
		redirect.Header = http.Header{"Location": {"https://example.org/other"}}
		return redirect, nil
	})
	if got, err := c.Summarize(context.Background(), "private text"); got != "" || err == nil || calls != 2 {
		t.Fatalf("got %q, %v in %d calls; want redirect rejected", got, err, calls)
	}
}

func TestTransportFailure(t *testing.T) {
	c := testClient(t, func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("test-key: private transport details")
	})
	if got, err := c.Summarize(context.Background(), "text"); got != "" || err != llm.ErrUnavailable {
		t.Fatalf("unexpected response %q, %v", got, err)
	}
}

func TestCanceledRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	c := testClient(t, func(r *http.Request) (*http.Response, error) {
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
	for _, cfg := range []Config{{}, {AuthorizationKey: "test-key", RootCAPEM: []byte("bad certificate")}} {
		if c, err := NewClient(cfg); c != nil || err == nil || strings.Contains(err.Error(), "test-key") {
			t.Fatal("invalid configuration must fail without exposing the key")
		}
	}
}
