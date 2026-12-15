package whispercpp

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
)

// Client запускает whisper-cli с локальной моделью для русской речи.
type Client struct {
	Binary string
	Model  string
}

func (c Client) Transcribe(ctx context.Context, recording io.Reader) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if recording == nil {
		return "", speech.ErrInvalidAudio
	}
	if c.Binary == "" || c.Model == "" {
		return "", speech.ErrUnavailable
	}

	// Читаем запись из stdin и забираем готовый текст из stdout без временных файлов.
	cmd := exec.CommandContext(ctx, c.Binary, "-m", c.Model, "-l", "ru", "-f", "-", "-np", "-otxt", "-of", "-")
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
		// В whisper.cpp код 3 означает сбой инициализации, 11 — ошибку файла.
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() == 3 {
			return "", fmt.Errorf("%w: %w", speech.ErrUnavailable, err)
		}
		if cmd.ProcessState.ExitCode() == 11 {
			return "", speech.ErrInvalidAudio
		}
		return "", fmt.Errorf("run whisper-cli: %w", err)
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
