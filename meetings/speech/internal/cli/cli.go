package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
)

// Transcribe передаёт запись через stdin и читает готовый текст из stdout.
func Transcribe(ctx context.Context, recording io.Reader, binary string, args ...string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if recording == nil {
		return "", speech.ErrInvalidAudio
	}
	if binary == "" {
		return "", speech.ErrUnavailable
	}

	cmd := command(ctx, binary, args...)
	input := &audioInput{src: recording}
	cmd.Stdin = input
	var output strings.Builder
	cmd.Stdout = &output
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if input.err != nil {
		return "", fmt.Errorf("read recording: %w", input.err)
	}
	if err != nil {
		// Оба клиента используют коды whisper-cli для ошибок запуска и формата.
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() == 3 {
			return "", fmt.Errorf("%w: %w", speech.ErrUnavailable, err)
		}
		if cmd.ProcessState.ExitCode() == 11 {
			return "", speech.ErrInvalidAudio
		}
		return "", fmt.Errorf("run speech client: %w", err)
	}
	text := strings.TrimSpace(output.String())
	if text == "" {
		return "", speech.ErrNoSpeech
	}
	return text, nil
}

// При обрыве потока код выхода процесса может скрыть ошибку хранилища.
type audioInput struct {
	src io.Reader
	err error
}

func (in *audioInput) Read(p []byte) (int, error) {
	n, err := in.src.Read(p)
	if err != nil && err != io.EOF {
		in.err = err
	}
	return n, err
}
