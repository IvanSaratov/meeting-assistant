package llm

import (
	"context"
	"errors"

	"github.com/IvanSaratov/meeting-assistant/meetings/internal/testmeeting"
)

// ErrUnknownTranscript возвращается при любом отличии от образца, включая пробелы.
var ErrUnknownTranscript = errors.New("unknown test transcript")

// TestClient выдаёт готовую выжимку для расшифровки из speech.TestClient.
type TestClient struct{}

func (TestClient) Summarize(ctx context.Context, transcript string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if transcript != testmeeting.Transcript {
		return "", ErrUnknownTranscript
	}
	return testmeeting.Summary, nil
}
