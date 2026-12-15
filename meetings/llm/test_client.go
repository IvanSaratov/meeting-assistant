package llm

import (
	"context"
	"errors"

	"github.com/IvanSaratov/meeting-assistant/meetings/internal/testmeeting"
)

// ErrUnknownTranscript означает, что тестовый клиент не узнал расшифровку.
var ErrUnknownTranscript = errors.New("unknown test transcript")

// TestClient возвращает подготовленную выжимку только для контрольной встречи.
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
