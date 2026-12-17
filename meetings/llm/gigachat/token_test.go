package gigachat

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/llm"
)

func tokenResponse(value string, ttl time.Duration) *http.Response {
	return response(200, fmt.Sprintf(`{"access_token":%q,"expires_at":%d}`, value, time.Now().Add(ttl).UnixMilli()))
}

func TestTokenLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		var headers []string
		c := testClient(t, Config{PartBytes: 1024}, func(r *http.Request) (*http.Response, error) {
			if r.URL.String() == tokenURL {
				calls++
				return tokenResponse(fmt.Sprintf("token-%d", calls), 5*time.Minute), nil
			}
			headers = append(headers, r.Header.Get("Authorization"))
			if len(headers) == 2 {
				// Пока модель обрабатывает первый фрагмент, до истечения токена остаётся минута.
				time.Sleep(time.Minute)
			}
			return chatAnswer("Итог"), nil
		})
		if _, err := c.Summarize(t.Context(), "text"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Minute)
		if _, err := c.Summarize(t.Context(), strings.Repeat("a", 2048)); err != nil {
			t.Fatal(err)
		}
		want := []string{"Bearer token-1", "Bearer token-1", "Bearer token-2", "Bearer token-2"}
		if !slices.Equal(headers, want) {
			t.Fatalf("unexpected token reuse across %d OAuth requests", calls)
		}
	})
}

func TestConcurrentTokenRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		release := make(chan struct{})
		c := testClient(t, Config{}, func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			select {
			case <-r.Context().Done():
				return nil, r.Context().Err()
			case <-release:
				return tokenResponse("shared", time.Hour), nil
			}
		})
		for range 5 {
			go func() {
				if got, err := c.accessToken(t.Context()); got != "shared" || err != nil {
					t.Errorf("expected shared token, got error %v", err)
				}
			}()
		}
		synctest.Wait()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := c.accessToken(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("waiting for token: %v", err)
		}
		close(release)
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatalf("got %d OAuth requests, want 1", calls.Load())
		}
	})
}

func TestTokenRefreshFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		release := make(chan struct{})
		c := testClient(t, Config{}, func(r *http.Request) (*http.Response, error) {
			if calls.Add(1) == 1 {
				<-release
				return response(503, "private"), nil
			}
			return tokenResponse("new", time.Hour), nil
		})
		for range 2 {
			go func() {
				if _, err := c.accessToken(t.Context()); err != llm.ErrUnavailable {
					t.Errorf("expected shared OAuth failure, got %v", err)
				}
			}()
		}
		synctest.Wait()
		close(release)
		synctest.Wait()
		if got, err := c.accessToken(t.Context()); got != "new" || err != nil || calls.Load() != 2 {
			t.Fatalf("got %d OAuth calls after recovery, error %v", calls.Load(), err)
		}
	})
}

func TestCanceledTokenRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var calls atomic.Int32
		c := testClient(t, Config{}, func(r *http.Request) (*http.Response, error) {
			if calls.Add(1) == 1 {
				<-r.Context().Done()
				return nil, r.Context().Err()
			}
			return tokenResponse("new", time.Hour), nil
		})
		go func() {
			if _, err := c.accessToken(ctx); err != context.Canceled {
				t.Errorf("expected canceled refresh, got %v", err)
			}
		}()
		synctest.Wait()
		go func() {
			if got, err := c.accessToken(t.Context()); got != "new" || err != nil {
				t.Errorf("second caller did not get a token: %v", err)
			}
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
	})
}

func TestRejectedToken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		delayed := false
		release := make(chan struct{})
		c := testClient(t, Config{}, func(r *http.Request) (*http.Response, error) {
			if r.URL.String() == tokenURL {
				calls++
				return tokenResponse(fmt.Sprintf("token-%d", calls), time.Hour), nil
			}
			if r.Header.Get("Authorization") == "Bearer token-1" {
				if !delayed {
					delayed = true
					<-release
				}
				return response(401, "private"), nil
			}
			return chatAnswer("Итог"), nil
		})
		summarize := func() {
			if got, err := c.Summarize(t.Context(), "text"); err != nil || got != "Итог" {
				t.Errorf("expected a summary after token refresh, got error %v", err)
			}
		}
		go summarize()
		synctest.Wait()
		summarize()
		// Запоздалый 401 от первого запроса не должен сбросить второй токен.
		close(release)
		synctest.Wait()
		summarize()
		if calls != 2 {
			t.Fatalf("got %d OAuth requests, want 2", calls)
		}
	})
}

func TestRejectedTokenRetryLimit(t *testing.T) {
	got, err := runChat(t, Config{}, "text",
		chatStep{prompt, "text", response(401, "private")},
		chatStep{prompt, "text", response(401, "private")},
	)
	if got != "" || err != llm.ErrAccessDenied {
		t.Fatalf("expected access denied after two attempts, got %v", err)
	}
}

func TestCanceledAfterTokenRejection(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := testClient(t, Config{}, func(r *http.Request) (*http.Response, error) {
		if ctx.Err() != nil {
			t.Fatal("sent a request after cancellation")
		}
		if r.URL.String() == tokenURL {
			return tokenResponse("old", time.Hour), nil
		}
		cancel()
		return response(401, "private"), nil
	})
	if _, err := c.Summarize(ctx, "text"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestTokenWithoutExpiry(t *testing.T) {
	calls := 0
	c := testClient(t, Config{}, func(*http.Request) (*http.Response, error) {
		calls++
		return response(200, token), nil
	})
	for range 2 {
		if got, err := c.accessToken(t.Context()); got != "test-token" || err != nil {
			t.Fatalf("expected a token for this request, got error %v", err)
		}
	}
	if calls != 2 {
		t.Fatal("cached a token with no expiration time")
	}
}
