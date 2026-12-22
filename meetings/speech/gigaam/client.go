package gigaam

import (
	"context"
	"errors"
	"io"
	"regexp"

	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech/internal/cli"
)

var (
	ErrInvalidModel  = errors.New("expected a GigaAM model name")
	ErrInvalidDevice = errors.New("GigaAM device must be auto, cpu or mps")
)

var modelName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`)

// Client запускает скрипт transcribe из локального окружения GigaAM.
type Client struct {
	Binary   string
	Model    string // По умолчанию v4_rnnt.
	Device   string // auto, cpu или mps. По умолчанию auto.
	CacheDir string // По умолчанию .cache рядом со скриптом.
}

// Validate проверяет имя модели и устройство без запуска Python.
func (c Client) Validate() error {
	if c.Model != "" && !modelName.MatchString(c.Model) {
		return ErrInvalidModel
	}
	switch c.Device {
	case "", "auto", "cpu", "mps":
		return nil
	default:
		return ErrInvalidDevice
	}
}

func (c Client) args(input string) []string {
	const defaultModel = "v4_rnnt"
	if c.Device == "" {
		c.Device = "auto"
	}
	if c.Model == "" {
		c.Model = defaultModel
	}
	// Старый скрипт принимает только запись и явно выбранное устройство.
	args := []string{input}
	switch {
	case c.CacheDir != "":
		args = append(args, c.Device, c.Model, c.CacheDir)
	case c.Model != defaultModel:
		args = append(args, c.Device, c.Model)
	case c.Device != "auto":
		args = append(args, c.Device)
	}
	return args
}

func (c Client) Transcribe(ctx context.Context, recording io.Reader) (string, error) {
	if err := c.Validate(); err != nil {
		return "", speech.ErrUnavailable
	}
	return cli.Transcribe(ctx, recording, c.Binary, c.args("-")...)
}
