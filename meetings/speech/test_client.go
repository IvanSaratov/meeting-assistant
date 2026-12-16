package speech

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"

	"github.com/IvanSaratov/meeting-assistant/meetings/internal/testmeeting"
)

// ErrUnknownRecording означает, что запись не передали или она отличается от образца.
var ErrUnknownRecording = errors.New("unknown test recording")

//go:embed testdata/meeting.txt
var testRecording string

// TestClient возвращает готовую расшифровку только для testdata/meeting.txt.
type TestClient struct{}

func (TestClient) Transcribe(ctx context.Context, recording io.Reader) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if recording == nil {
		return "", ErrUnknownRecording
	}

	// Лишний байт отличает контрольный файл от начала более длинной записи.
	buf := make([]byte, len(testRecording)+1)
	n := 0
	for n < len(buf) {
		count, err := recording.Read(buf[n:])
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		n += count
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("read test recording: %w", err)
		}
	}
	if string(buf[:n]) != testRecording {
		return "", ErrUnknownRecording
	}
	return testmeeting.Transcript, nil
}
