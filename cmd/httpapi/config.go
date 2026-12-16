package main

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/IvanSaratov/meeting-assistant/cmd/ui"
	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/llm"
	"github.com/IvanSaratov/meeting-assistant/meetings/llm/gigachat"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech/gigaam"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech/whispercpp"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage/postgres"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker/local"
)

type config struct {
	http           httpConfig
	database       postgres.Config
	recordings     meetings.RecordingConfig
	worker         local.Config
	cleanupTimeout time.Duration
	pollIntervals  ui.PollIntervals
}

type httpConfig struct {
	addr            string
	headerTimeout   time.Duration
	shutdownTimeout time.Duration
}

func loadConfig(get func(string) string) (config, error) {
	var cfg config
	cfg.database.DSN = get("DATABASE_URL")
	if strings.TrimSpace(cfg.database.DSN) == "" {
		return config{}, errors.New("DATABASE_URL is required")
	}
	cfg.database.Password = get("PGPASSWORD")
	for _, setting := range []struct {
		name string
		dst  *int
	}{
		{"DATABASE_MAX_OPEN_CONNS", &cfg.database.MaxOpenConns},
		{"WORKER_CONCURRENCY", &cfg.worker.Concurrency},
		{"MEETING_DESCRIPTION_LENGTH", &cfg.recordings.DescriptionLength},
	} {
		if value := get(setting.name); value != "" {
			n, err := strconv.Atoi(value)
			if err != nil || n <= 0 {
				return config{}, fmt.Errorf("%s must be a positive integer", setting.name)
			}
			*setting.dst = n
		}
	}
	cfg.http = httpConfig{addr: get("HTTP_ADDR"), headerTimeout: 5 * time.Second, shutdownTimeout: 5 * time.Second}
	cfg.worker.ShutdownTimeout = 5 * time.Second
	cfg.cleanupTimeout = time.Second
	if cfg.http.addr == "" {
		cfg.http.addr = "127.0.0.1:8080"
	}
	cfg.recordings.TempDir = get("RECORDING_TEMP_DIR")
	if dir := cfg.recordings.TempDir; dir != "" {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return config{}, errors.New("RECORDING_TEMP_DIR must be an existing directory")
		}
	}
	if value := get("RECORDING_MAX_MB"); value != "" {
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n <= 0 || n > math.MaxInt64>>20 {
			return config{}, errors.New("укажите положительный размер RECORDING_MAX_MB в МиБ")
		}
		cfg.recordings.MaxBytes = n << 20
	} else if value := get("RECORDING_MAX_BYTES"); value != "" {
		// В старых .env лимит уже задан в байтах.
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n <= 0 {
			return config{}, errors.New("RECORDING_MAX_BYTES must be a positive integer")
		}
		cfg.recordings.MaxBytes = n
	}
	for _, setting := range []struct {
		name string
		dst  *time.Duration
	}{
		{"HTTP_READ_HEADER_TIMEOUT", &cfg.http.headerTimeout},
		{"HTTP_SHUTDOWN_TIMEOUT", &cfg.http.shutdownTimeout},
		{"DATABASE_CONNECT_TIMEOUT", &cfg.database.ConnectTimeout},
		{"WORKER_POLL_INTERVAL", &cfg.worker.PollInterval},
		{"WORKER_SHUTDOWN_TIMEOUT", &cfg.worker.ShutdownTimeout},
		{"WORKER_CLEANUP_TIMEOUT", &cfg.cleanupTimeout},
		{"UI_STATUS_POLL_INTERVAL", &cfg.pollIntervals.Status},
		{"UI_LIST_POLL_INTERVAL", &cfg.pollIntervals.List},
		{"SPEECH_TIMEOUT", &cfg.recordings.SpeechTimeout},
		{"LLM_TIMEOUT", &cfg.recordings.LLMTimeout},
	} {
		if value := get(setting.name); value != "" {
			d, err := time.ParseDuration(value)
			if err != nil || d <= 0 {
				return config{}, fmt.Errorf("для %s укажите положительную длительность, например 5s", setting.name)
			}
			// setTimeout принимает задержку в миллисекундах в пределах int32.
			if strings.HasPrefix(setting.name, "UI_") && (d < time.Millisecond || d > math.MaxInt32*time.Millisecond) {
				return config{}, fmt.Errorf("%s должен быть от 1ms до 2147483647ms", setting.name)
			}
			*setting.dst = d
		}
	}
	var err error
	cfg.recordings.Speech, err = newSpeechClient(get)
	if err != nil {
		return config{}, err
	}
	cfg.recordings.LLM, err = newLLMClient(get)
	if err != nil {
		return config{}, err
	}
	return cfg, nil
}

func newSpeechClient(get func(string) string) (speech.Client, error) {
	switch strings.TrimSpace(get("SPEECH_PROVIDER")) {
	case "", "off":
		return nil, nil
	case "test":
		return speech.TestClient{}, nil
	case "whispercpp":
		client := whispercpp.Client{Binary: get("WHISPER_BINARY"), Model: get("WHISPER_MODEL"), Language: get("WHISPER_LANGUAGE")}
		if strings.TrimSpace(client.Binary) == "" || strings.TrimSpace(client.Model) == "" {
			return nil, errors.New("WHISPER_BINARY and WHISPER_MODEL are required for whisper.cpp")
		}
		return client, nil
	case "gigaam":
		client := gigaam.Client{
			Binary: get("GIGAAM_BINARY"), Model: get("GIGAAM_MODEL"),
			Device: get("GIGAAM_DEVICE"), CacheDir: get("GIGAAM_CACHE_DIR"),
		}
		if strings.TrimSpace(client.Binary) == "" {
			return nil, errors.New("GIGAAM_BINARY is required for GigaAM")
		}
		if err := client.Validate(); err != nil {
			if errors.Is(err, gigaam.ErrInvalidDevice) {
				return nil, errors.New("для GIGAAM_DEVICE выберите auto, cpu или mps")
			}
			return nil, errors.New("укажите имя модели в GIGAAM_MODEL без пути к файлу")
		}
		return client, nil
	default:
		return nil, errors.New("SPEECH_PROVIDER must be off, test, whispercpp or gigaam")
	}
}

func newLLMClient(get func(string) string) (llm.Client, error) {
	switch strings.TrimSpace(get("LLM_PROVIDER")) {
	case "", "off":
		return nil, nil
	case "test":
		return llm.TestClient{}, nil
	case "gigachat":
		cfg := gigachat.Config{
			AuthorizationKey: get("GIGACHAT_AUTHORIZATION_KEY"),
			Model:            get("GIGACHAT_MODEL"),
			Scope:            get("GIGACHAT_SCOPE"),
		}
		if value := get("GIGACHAT_TEMPERATURE"); value != "" {
			n, err := strconv.ParseFloat(value, 64)
			if err != nil {
				return nil, errors.New("для GIGACHAT_TEMPERATURE укажите число от 0 до 2")
			}
			cfg.Temperature = n
		}
		if value := get("GIGACHAT_PART_BYTES"); value != "" {
			n, err := strconv.Atoi(value)
			if err != nil || n <= 0 {
				return nil, errors.New("для GIGACHAT_PART_BYTES укажите целое число от 1024")
			}
			cfg.PartBytes = n
		}
		if pem := get("GIGACHAT_ROOT_CA_PEM"); pem != "" {
			cfg.RootCAPEM = []byte(strings.ReplaceAll(pem, `\n`, "\n"))
		}
		client, err := gigachat.NewClient(cfg)
		switch {
		case errors.Is(err, llm.ErrAccessDenied):
			return nil, errors.New("invalid or missing GIGACHAT_AUTHORIZATION_KEY")
		case errors.Is(err, gigachat.ErrInvalidScope):
			return nil, errors.New("для GIGACHAT_SCOPE выберите GIGACHAT_API_PERS, GIGACHAT_API_B2B или GIGACHAT_API_CORP")
		case errors.Is(err, gigachat.ErrInvalidTemperature):
			return nil, errors.New("для GIGACHAT_TEMPERATURE укажите число от 0 до 2")
		case errors.Is(err, gigachat.ErrInvalidPartBytes):
			return nil, errors.New("для GIGACHAT_PART_BYTES укажите целое число от 1024")
		case err != nil:
			return nil, errors.New("invalid GIGACHAT_ROOT_CA_PEM")
		}
		return client, nil
	default:
		return nil, errors.New("LLM_PROVIDER must be off, test or gigachat")
	}
}
