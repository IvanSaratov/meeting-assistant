package gigachat

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/sethvargo/go-retry"

	"github.com/IvanSaratov/meeting-assistant/meetings/llm"
)

type oauthToken struct {
	Value     string `json:"access_token"`
	ExpiresAt int64  `json:"expires_at"`
}

type tokenRequest struct {
	done  chan struct{}
	token string
	err   error
}

func (c *Client) accessToken(ctx context.Context) (string, error) {
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		c.tokenMu.Lock()
		if time.Until(time.UnixMilli(c.token.ExpiresAt)) > time.Minute {
			value := c.token.Value
			c.tokenMu.Unlock()
			return value, nil
		}

		pending := c.pending
		if pending == nil {
			pending = &tokenRequest{done: make(chan struct{})}
			c.pending = pending
			c.tokenMu.Unlock()
			return c.refreshToken(ctx, pending)
		}
		c.tokenMu.Unlock()

		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-pending.done:
			// Отмена запроса одного воркера не должна прерывать остальные выжимки.
			if pending.err == context.Canceled || pending.err == context.DeadlineExceeded {
				continue
			}
			return pending.token, pending.err
		}
	}
}

func (c *Client) refreshToken(ctx context.Context, pending *tokenRequest) (string, error) {
	backoff := retry.WithMaxRetries(maxAttempts-1, retry.NewExponential(time.Second))
	token, err := retry.DoValue(ctx, backoff, c.requestToken)
	// При отмене во время паузы go-retry добавляет к ошибке контекста последнюю ошибку OAuth.
	if cause := ctx.Err(); cause != nil {
		err = cause
	}
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	// Без срока действия токен можно использовать сейчас, но не сохранять для следующих запросов.
	if err == nil && token.ExpiresAt != 0 {
		c.token = token
	}
	pending.token, pending.err = token.Value, err
	c.pending = nil
	close(pending.done)
	return token.Value, err
}

func (c *Client) discardToken(value string) {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	// К моменту ответа другой воркер мог уже обновить токен.
	if c.token.Value == value {
		c.token = oauthToken{}
	}
}

func (c *Client) requestToken(ctx context.Context) (oauthToken, error) {
	id, err := uuid.NewRandom()
	if err != nil {
		return oauthToken{}, err
	}
	form := url.Values{"scope": {c.scope}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return oauthToken{}, err
	}
	req.Header.Set("Authorization", "Basic "+c.key)
	req.Header.Set("RqUID", id.String())
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var token oauthToken
	if err := c.do(req, &token); err != nil {
		if err == llm.ErrRateLimited {
			return oauthToken{}, retry.RetryableError(err)
		}
		return oauthToken{}, err
	}
	expired := token.ExpiresAt != 0 && token.ExpiresAt <= time.Now().UnixMilli()
	if strings.TrimSpace(token.Value) == "" || expired {
		return oauthToken{}, llm.ErrInvalidResponse
	}
	return token, nil
}
