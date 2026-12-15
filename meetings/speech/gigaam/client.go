package gigaam

import (
	"context"
	"io"

	"github.com/IvanSaratov/meeting-assistant/meetings/speech/internal/cli"
)

// Client запускает скрипт transcribe из локального окружения GigaAM.
type Client struct {
	Binary string
}

func (c Client) Transcribe(ctx context.Context, recording io.Reader) (string, error) {
	return cli.Transcribe(ctx, recording, c.Binary, "-")
}
