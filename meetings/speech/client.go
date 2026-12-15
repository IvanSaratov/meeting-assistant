package speech

import (
	"context"
	"errors"
	"io"
)

var (
	ErrInvalidAudio = errors.New("unsupported or damaged audio")
	ErrUnavailable  = errors.New("speech recognition unavailable")
	ErrNoSpeech     = errors.New("no speech recognized")
)

// Client возвращает полную расшифровку записи.
type Client interface {
	Transcribe(ctx context.Context, recording io.Reader) (string, error)
}
