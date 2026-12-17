package gigachat

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/sethvargo/go-retry"

	"github.com/IvanSaratov/meeting-assistant/meetings/llm"
)

const (
	tokenURL    = "https://ngw.devices.sberbank.ru:9443/api/v2/oauth"
	chatURL     = "https://api.giga.chat/v1/chat/completions"
	maxAttempts = 3
)

var (
	ErrInvalidScope       = errors.New("invalid GigaChat scope")
	ErrInvalidTemperature = errors.New("GigaChat temperature must be between 0 and 2")
	ErrInvalidPartBytes   = errors.New("GigaChat part size must be at least 1024 bytes")
	errTokenRejected      = errors.New("GigaChat rejected the access token")
)

// Config задаёт параметры доступа к GigaChat и формирования выжимки.
type Config struct {
	AuthorizationKey string
	Model            string
	// Scope должен соответствовать ключу. По умолчанию используется доступ для физлиц.
	Scope string
	// Temperature принимает значения от 0 до 2 включительно.
	Temperature float64
	// PartBytes ограничивает размер фрагмента расшифровки и суммарный размер
	// заметок перед итоговым запросом. Минимум 1 КиБ, по умолчанию 96 КиБ.
	PartBytes int
	// RootCAPEM задаёт корневые сертификаты для этого клиента.
	// Если поле равно nil, клиент использует системные сертификаты.
	RootCAPEM []byte
}

// Client запрашивает выжимку через GigaChat API.
type Client struct {
	key         string
	model       string
	scope       string
	temperature float64
	partBytes   int
	http        http.Client

	tokenMu sync.Mutex
	token   oauthToken
	pending *tokenRequest
}

func NewClient(cfg Config) (*Client, error) {
	key := strings.TrimSpace(cfg.AuthorizationKey)
	if key == "" || strings.ContainsAny(key, " \t\r\n") {
		return nil, llm.ErrAccessDenied
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = "GigaChat-3-Ultra"
	}
	scope := strings.TrimSpace(cfg.Scope)
	switch scope {
	case "":
		scope = "GIGACHAT_API_PERS"
	case "GIGACHAT_API_PERS", "GIGACHAT_API_B2B", "GIGACHAT_API_CORP":
	default:
		return nil, ErrInvalidScope
	}
	if math.IsNaN(cfg.Temperature) || cfg.Temperature < 0 || cfg.Temperature > 2 {
		return nil, ErrInvalidTemperature
	}
	if cfg.PartBytes == 0 {
		cfg.PartBytes = defaultPartBytes
	}
	if cfg.PartBytes < 1024 {
		return nil, ErrInvalidPartBytes
	}
	c := &Client{
		key: key, model: model, scope: scope,
		temperature: cfg.Temperature, partBytes: cfg.PartBytes,
	}
	// Запрещаем редиректы, чтобы ключ и текст встречи не ушли на другой адрес.
	c.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if cfg.RootCAPEM != nil {
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(cfg.RootCAPEM) {
			return nil, errors.New("invalid GigaChat root certificate")
		}
		c.http.Transport = &http.Transport{
			Proxy:             http.ProxyFromEnvironment,
			IdleConnTimeout:   90 * time.Second,
			ForceAttemptHTTP2: true,
			TLSClientConfig:   &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		}
	}
	return c, nil
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

//go:embed prompts/summary.txt
var prompt string

// Summarize возвращает одну выжимку, даже если разбивает расшифровку на части.
// Все запросы выполняются в одном контексте.
func (c *Client) Summarize(ctx context.Context, transcript string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !utf8.ValidString(transcript) {
		return "", llm.ErrInvalidRequest
	}
	if len(transcript) <= c.partBytes {
		return c.complete(ctx, prompt, transcript)
	}
	var notes strings.Builder
	for part := range transcriptParts(transcript, c.partBytes) {
		text, err := c.complete(ctx, notesPrompt, part)
		if err != nil {
			return "", err
		}
		if notes.Len() > 0 {
			notes.WriteString("\n\n")
		}
		if notes.Len()+len(text) > c.partBytes {
			return "", llm.ErrInvalidRequest
		}
		notes.WriteString(text)
	}
	return c.complete(ctx, mergePrompt, notes.String())
}

func (c *Client) complete(ctx context.Context, instruction, text string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	body, err := json.Marshal(struct {
		Model       string    `json:"model"`
		Temperature float64   `json:"temperature"`
		Messages    []message `json:"messages"`
	}{
		Model:       c.model,
		Temperature: c.temperature,
		Messages: []message{
			{Role: "system", Content: strings.TrimSpace(instruction)},
			{Role: "user", Content: text},
		},
	})
	if err != nil {
		return "", err
	}
	var result struct {
		Choices []struct {
			FinishReason string  `json:"finish_reason"`
			Message      message `json:"message"`
		} `json:"choices"`
	}
	if err := c.sendChat(ctx, body, &result); err != nil {
		return "", err
	}
	if len(result.Choices) == 0 || result.Choices[0].FinishReason != "stop" {
		return "", llm.ErrInvalidResponse
	}
	answer := result.Choices[0].Message
	summary := strings.TrimSpace(answer.Content)
	if answer.Role != "assistant" || summary == "" {
		return "", llm.ErrInvalidResponse
	}
	return summary, nil
}

func (c *Client) sendChat(ctx context.Context, body []byte, result any) error {
	// После 401 повторяем запрос сразу, но он тоже входит в общий лимит.
	attempts := 0
	refreshed := false
	err := retry.Do(ctx, retry.NewExponential(time.Second), func(ctx context.Context) error {
		for attempts < maxAttempts {
			token, err := c.accessToken(ctx)
			if err != nil {
				return err
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, chatURL, bytes.NewReader(body))
			if err != nil {
				return err
			}
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			attempts++
			err = c.do(req, result)
			if err == llm.ErrRateLimited && attempts < maxAttempts {
				return retry.RetryableError(err)
			}
			if err != errTokenRejected {
				return err
			}
			if refreshed {
				break
			}
			refreshed = true
		}
		return llm.ErrAccessDenied
	})
	if cause := ctx.Err(); cause != nil {
		return cause
	}
	return err
}

// Если ответ потерялся, GigaChat уже мог списать токены за генерацию.
func unavailable(req *http.Request) error {
	if req.URL.String() == tokenURL {
		return retry.RetryableError(llm.ErrUnavailable)
	}
	return llm.ErrUnavailable
}

func (c *Client) do(req *http.Request, result any) error {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "meeting-assistant")
	resp, err := c.http.Do(req)
	if err != nil {
		if cause := req.Context().Err(); cause != nil {
			return cause
		}
		if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
			return llm.ErrUnavailable
		}
		return unavailable(req)
	}
	defer resp.Body.Close()
	// Тело ошибки провайдера может содержать данные запроса.
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		if value, ok := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer "); ok {
			c.discardToken(value)
			return errTokenRejected
		}
		return llm.ErrAccessDenied
	case http.StatusForbidden:
		return llm.ErrAccessDenied
	case http.StatusPaymentRequired:
		return llm.ErrQuotaExceeded
	case http.StatusTooManyRequests:
		return llm.ErrRateLimited
	case http.StatusRequestTimeout, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return unavailable(req)
	case http.StatusBadRequest, http.StatusNotFound, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return llm.ErrInvalidRequest
	case http.StatusOK:
	default:
		return llm.ErrUnavailable
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if cause := req.Context().Err(); cause != nil {
		return cause
	}
	if err != nil {
		return unavailable(req)
	}
	if len(data) > limit || json.Unmarshal(data, result) != nil {
		return llm.ErrInvalidResponse
	}
	return nil
}
