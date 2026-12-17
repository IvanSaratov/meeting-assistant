package main

import (
	"errors"
	"math"
	"os"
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
		return config{}, errors.New("укажите подключение к PostgreSQL в DATABASE_URL")
	}
	var s serverSettings
	if err := parseSettings(get, &s); err != nil {
		return config{}, err
	}
	if s.RecordingMB <= 0 || s.RecordingMB > math.MaxInt64>>20 {
		return config{}, errors.New("укажите положительный размер RECORDING_MAX_MB в МиБ")
	}
	// setTimeout принимает задержку в миллисекундах в пределах int32.
	if s.StatusPoll < time.Millisecond || s.StatusPoll > math.MaxInt32*time.Millisecond {
		return config{}, errors.New("UI_STATUS_POLL_INTERVAL должен быть от 1ms до 2147483647ms")
	}
	if s.ListPoll < time.Millisecond || s.ListPoll > math.MaxInt32*time.Millisecond {
		return config{}, errors.New("UI_LIST_POLL_INTERVAL должен быть от 1ms до 2147483647ms")
	}

	cfg.http = httpConfig{addr: s.Addr, headerTimeout: s.HeaderTimeout, shutdownTimeout: s.ShutdownTimeout}
	cfg.database.Password = get("PGPASSWORD")
	cfg.database.ConnectTimeout = s.ConnectTimeout
	cfg.database.MaxOpenConns = s.MaxOpenConns
	cfg.worker = local.Config{Concurrency: s.Concurrency, PollInterval: s.PollInterval, ShutdownTimeout: s.WorkerShutdown}
	cfg.cleanupTimeout = s.CleanupTimeout
	cfg.pollIntervals = ui.PollIntervals{Status: s.StatusPoll, List: s.ListPoll}
	cfg.recordings = meetings.RecordingConfig{
		TempDir: get("RECORDING_TEMP_DIR"), MaxBytes: s.RecordingMB << 20, DescriptionLength: s.DescriptionLength,
		SpeechTimeout: s.SpeechTimeout, LLMTimeout: s.LLMTimeout,
	}
	if dir := cfg.recordings.TempDir; dir != "" {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return config{}, errors.New("укажите существующий каталог в RECORDING_TEMP_DIR")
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
		var settings struct {
			Temperature float64 `env:"GIGACHAT_TEMPERATURE"`
			PartBytes   int     `env:"GIGACHAT_PART_BYTES" envDefault:"98304"`
		}
		if err := parseSettings(get, &settings); err != nil {
			return nil, err
		}
		cfg := gigachat.Config{
			AuthorizationKey: get("GIGACHAT_AUTHORIZATION_KEY"),
			Model:            get("GIGACHAT_MODEL"),
			Scope:            get("GIGACHAT_SCOPE"),
			Temperature:      settings.Temperature,
			PartBytes:        settings.PartBytes,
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
