package speech

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
)

// ErrUnknownRecording означает, что тестовый клиент не узнал контрольную запись.
var ErrUnknownRecording = errors.New("unknown test recording")

//go:embed testdata/meeting.txt
var testRecording string

const testTranscript = "В пятницу в десять утра показываем заказчику новый каталог.\n" +
	"До четверга Ольга проверит цены, а Илья добавит фотографии.\n" +
	"Ссылку на каталог отправим заказчику после показа."

// TestClient возвращает подготовленный текст только для контрольного файла.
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
	return testTranscript, nil
}
