package whispercpp

import (
	"context"
	"io"

	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech/internal/cli"
)

// Client запускает whisper-cli с локальной моделью.
type Client struct {
	Binary   string
	Model    string
	Language string // По умолчанию ru.
}

func (c Client) Transcribe(ctx context.Context, recording io.Reader) (string, error) {
	if c.Model == "" {
		return "", speech.ErrUnavailable
	}
	if c.Language == "" {
		c.Language = "ru"
	}
	return cli.Transcribe(ctx, recording, c.Binary, "-m", c.Model, "-l", c.Language, "-f", "-", "-np", "-otxt", "-of", "-")
}
