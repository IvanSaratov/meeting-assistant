package whispercpp

import (
	"context"
	"io"

	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech/internal/cli"
)

// Client запускает whisper-cli с локальной моделью для русской речи.
type Client struct {
	Binary string
	Model  string
}

func (c Client) Transcribe(ctx context.Context, recording io.Reader) (string, error) {
	if c.Model == "" {
		return "", speech.ErrUnavailable
	}
	return cli.Transcribe(ctx, recording, c.Binary, "-m", c.Model, "-l", "ru", "-f", "-", "-np", "-otxt", "-of", "-")
}
