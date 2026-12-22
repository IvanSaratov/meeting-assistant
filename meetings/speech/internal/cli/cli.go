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

	cmd := Command(ctx, binary, args...)
	input := &audioInput{src: recording}
	cmd.Stdin = input
	var output strings.Builder
	cmd.Stdout = &output
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if input.err != nil && input.err != io.EOF {
		return "", fmt.Errorf("read recording: %w", input.err)
	}
	if err != nil {
		// Коды 3 и 11 в скрипте GigaAM выбраны для совместимости с whisper-cli.
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() == 3 {
			return "", fmt.Errorf("%w: %w", speech.ErrUnavailable, err)
		}
		if cmd.ProcessState.ExitCode() == 11 {
			return "", speech.ErrInvalidAudio
		}
		return "", fmt.Errorf("run speech client: %w", err)
	}
	// Процесс может закрыть stdin раньше времени и завершиться с кодом 0.
	if !input.done {
		return "", fmt.Errorf("send recording: %w", io.ErrUnexpectedEOF)
	}
	text := strings.TrimSpace(output.String())
	if text == "" {
		return "", speech.ErrNoSpeech
	}
	return text, nil
}

// При обрыве потока код выхода процесса может скрыть ошибку хранилища.
type audioInput struct {
	src  io.Reader
	err  error
	done bool
}

func (in *audioInput) Read(p []byte) (int, error) {
	if in.err == nil {
		n, err := in.src.Read(p)
		in.err = err
		// Откладываем EOF до следующего чтения, чтобы успеть передать последние байты в stdin.
		if n > 0 {
			return n, nil
		}
	}
	in.done = in.err == io.EOF
	return 0, in.err
}
