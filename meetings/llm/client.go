package llm

import (
	"context"
	"errors"
)

var (
	ErrAccessDenied    = errors.New("LLM access denied")
	ErrQuotaExceeded   = errors.New("LLM token quota exhausted")
	ErrRateLimited     = errors.New("LLM request rate exceeded")
	ErrInvalidRequest  = errors.New("LLM request rejected")
	ErrUnavailable     = errors.New("LLM unavailable")
	ErrInvalidResponse = errors.New("invalid or incomplete LLM response")
)

// Client составляет краткую выжимку по расшифровке встречи.
type Client interface {
	Summarize(ctx context.Context, transcript string) (string, error)
}
