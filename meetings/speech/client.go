package speech

import (
	"context"
	"io"
)

// Client возвращает полную расшифровку записи.
type Client interface {
	Transcribe(ctx context.Context, recording io.Reader) (string, error)
}
