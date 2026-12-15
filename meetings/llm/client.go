package llm

import "context"

// Client составляет краткую выжимку по расшифровке встречи.
type Client interface {
	Summarize(ctx context.Context, transcript string) (string, error)
}
