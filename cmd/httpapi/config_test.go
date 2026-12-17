package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/llm"
	"github.com/IvanSaratov/meeting-assistant/meetings/llm/gigachat"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech/gigaam"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech/whispercpp"
)

func TestReadEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	t.Setenv("HTTP_ADDR", ":9090")
	t.Setenv("GIGACHAT_AUTHORIZATION_KEY", "")
	t.Setenv("HTTP_CONFIG", "missing.json")
	get, err := readEnv(path)
	if err != nil || get("HTTP_ADDR") != ":9090" {
		t.Fatal("expected environment-only startup")
	}
	const data = "HTTP_ADDR=:8080\nGIGACHAT_AUTHORIZATION_KEY=private\nLOCAL_TEST_SETTING='value $1'\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	get, err = readEnv(path)
	if err != nil || get("HTTP_ADDR") != ":9090" || get("GIGACHAT_AUTHORIZATION_KEY") != "" ||
		get("LOCAL_TEST_SETTING") != "value $1" {
		t.Fatal("environment must override file settings, including explicitly empty values")
	}
	if _, ok := os.LookupEnv("LOCAL_TEST_SETTING"); ok {
		t.Fatal("loading the file modified the process environment")
	}
	if err := os.WriteFile(path, []byte("INVALID! private\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readEnv(path); err == nil || !strings.Contains(err.Error(), ".env") || strings.Contains(err.Error(), "private") {
		t.Fatal("expected a safe .env parse error")
	}
}

func TestConfigDefaults(t *testing.T) {
	cfg, err := loadConfig(func(name string) string {
		if name == "DATABASE_URL" {
			return "host=test"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.http.addr != "127.0.0.1:8080" || cfg.http.headerTimeout != 5*time.Second || cfg.http.shutdownTimeout != 5*time.Second ||
		cfg.worker.ShutdownTimeout != 5*time.Second || cfg.cleanupTimeout != time.Second ||
		cfg.database.DSN != "host=test" || cfg.recordings.Speech != nil || cfg.recordings.LLM != nil {
		t.Fatal("unexpected defaults")
	}
}

func TestLegacyRecordingLimitIgnored(t *testing.T) {
	values := map[string]string{"DATABASE_URL": "host=test", "RECORDING_MAX_BYTES": "private"}
	if _, err := loadConfig(func(name string) string { return values[name] }); err != nil {
		t.Fatalf("unexpected error for retired setting: %v", err)
	}
}

func TestConfigOverrides(t *testing.T) {
	env := map[string]string{
		"DATABASE_URL": "host=test", "PGPASSWORD": "test-pass",
		"DATABASE_MAX_OPEN_CONNS": "7", "DATABASE_CONNECT_TIMEOUT": "8s",
		"WORKER_CONCURRENCY": "2", "WORKER_POLL_INTERVAL": "250ms", "WORKER_SHUTDOWN_TIMEOUT": "20s",
		"HTTP_ADDR": ":9091", "HTTP_READ_HEADER_TIMEOUT": "4s", "HTTP_SHUTDOWN_TIMEOUT": "12s",
		"RECORDING_MAX_MB": "3", "RECORDING_TEMP_DIR": t.TempDir(),
		"SPEECH_TIMEOUT": "32m", "LLM_TIMEOUT": "45s",
		"SPEECH_PROVIDER": "test", "LLM_PROVIDER": "test",
	}
	get := func(name string) string { return env[name] }
	cfg, err := loadConfig(get)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.database.Password != "test-pass" || cfg.database.MaxOpenConns != 7 || cfg.database.ConnectTimeout != 8*time.Second ||
		cfg.http.addr != ":9091" || cfg.http.headerTimeout != 4*time.Second || cfg.http.shutdownTimeout != 12*time.Second {
		t.Fatal("database or HTTP settings ignored")
	}
	if cfg.worker.Concurrency != 2 || cfg.worker.PollInterval != 250*time.Millisecond || cfg.worker.ShutdownTimeout != 20*time.Second {
		t.Fatal("worker settings ignored")
	}
	r := cfg.recordings
	if r.MaxBytes != 3<<20 || r.TempDir != env["RECORDING_TEMP_DIR"] || r.SpeechTimeout != 32*time.Minute ||
		r.LLMTimeout != 45*time.Second || r.Speech != (speech.TestClient{}) || r.LLM != (llm.TestClient{}) {
		t.Fatal("recording settings ignored")
	}
}

func TestLargeDescriptionLength(t *testing.T) {
	if strconv.IntSize == 32 {
		t.Skip("value does not fit in an int")
	}
	values := map[string]string{"DATABASE_URL": "host=test", "MEETING_DESCRIPTION_LENGTH": "2147483648"}
	cfg, err := loadConfig(func(name string) string { return values[name] })
	if err != nil || int64(cfg.recordings.DescriptionLength) != 1<<31 {
		t.Fatalf("unexpected description length %d, error %v", cfg.recordings.DescriptionLength, err)
	}
}

func TestProviderConfig(t *testing.T) {
	env := map[string]string{
		"DATABASE_URL": "host=test", "SPEECH_PROVIDER": "whispercpp", "LLM_PROVIDER": "gigachat",
		"WHISPER_BINARY": "whisper-cli", "WHISPER_MODEL": "model.bin", "WHISPER_LANGUAGE": "en",
		"GIGACHAT_AUTHORIZATION_KEY": "test", "GIGACHAT_SCOPE": "GIGACHAT_API_B2B",
		"GIGACHAT_TEMPERATURE": "0.4", "GIGACHAT_PART_BYTES": "65536",
	}
	get := func(name string) string { return env[name] }
	cfg, err := loadConfig(get)
	if err != nil || cfg.recordings.Speech != (whispercpp.Client{Binary: "whisper-cli", Model: "model.bin", Language: "en"}) {
		t.Fatal("expected configured whisper.cpp")
	}
	if _, ok := cfg.recordings.LLM.(*gigachat.Client); !ok {
		t.Fatal("expected GigaChat")
	}
	env["SPEECH_PROVIDER"] = "gigaam"
	env["GIGAAM_BINARY"] = "transcribe"
	env["GIGAAM_MODEL"] = "v4_ctc"
	env["GIGAAM_DEVICE"] = "cpu"
	env["GIGAAM_CACHE_DIR"] = "cache"
	env["LLM_PROVIDER"] = "off"
	env["GIGACHAT_ROOT_CA_PEM"] = "invalid"
	env["GIGACHAT_TEMPERATURE"] = "invalid"
	cfg, err = loadConfig(get)
	want := gigaam.Client{Binary: "transcribe", Model: "v4_ctc", Device: "cpu", CacheDir: "cache"}
	if err != nil || cfg.recordings.Speech != want || cfg.recordings.LLM != nil {
		t.Fatal("expected configured GigaAM and disabled LLM")
	}
	env["SPEECH_PROVIDER"] = "off"
	cfg, err = loadConfig(get)
	if err != nil || cfg.recordings.Speech != nil {
		t.Fatal("expected disabled speech recognition")
	}
}

func TestConfigErrorsHideValues(t *testing.T) {
	for _, tc := range []struct{ name, value string }{
		{"DATABASE_URL", " "}, {"DATABASE_MAX_OPEN_CONNS", "0"}, {"DATABASE_CONNECT_TIMEOUT", "-1s"},
		{"WORKER_CONCURRENCY", "0"}, {"WORKER_CONCURRENCY", "-1"}, {"WORKER_CONCURRENCY", "private"},
		{"WORKER_POLL_INTERVAL", "0s"}, {"WORKER_POLL_INTERVAL", "private"},
		{"WORKER_SHUTDOWN_TIMEOUT", "0s"}, {"WORKER_SHUTDOWN_TIMEOUT", "-1s"}, {"WORKER_SHUTDOWN_TIMEOUT", "private"},
		{"HTTP_READ_HEADER_TIMEOUT", "private"}, {"HTTP_SHUTDOWN_TIMEOUT", "0s"},
		{"RECORDING_MAX_MB", "-1"}, {"RECORDING_MAX_MB", "8796093022208"}, {"RECORDING_MAX_MB", "private"},
		{"MEETING_DESCRIPTION_LENGTH", "0"},
		{"WORKER_CLEANUP_TIMEOUT", "-1s"}, {"UI_LIST_POLL_INTERVAL", "1h1d"}, {"UI_STATUS_POLL_INTERVAL", "1ns"},
		{"UI_LIST_POLL_INTERVAL", "999h"},
		{"RECORDING_TEMP_DIR", filepath.Join(t.TempDir(), "private")},
		{"SPEECH_TIMEOUT", "0s"}, {"LLM_TIMEOUT", "private"},
		{"SPEECH_PROVIDER", "private"}, {"LLM_PROVIDER", "private"},
		{"WHISPER_BINARY", ""}, {"WHISPER_MODEL", ""}, {"GIGAAM_BINARY", ""},
		{"GIGACHAT_AUTHORIZATION_KEY", ""}, {"GIGACHAT_AUTHORIZATION_KEY", "bad private"},
		{"GIGACHAT_ROOT_CA_PEM", "private"},
		{"GIGACHAT_TEMPERATURE", "NaN"}, {"GIGACHAT_TEMPERATURE", "private"}, {"GIGACHAT_SCOPE", "private"},
		{"GIGACHAT_PART_BYTES", "0"}, {"GIGACHAT_PART_BYTES", "1"},
		{"GIGAAM_DEVICE", "private"}, {"GIGAAM_MODEL", "/private/model"},
	} {
		env := map[string]string{
			"DATABASE_URL": "host=test", "SPEECH_PROVIDER": "whispercpp", "LLM_PROVIDER": "gigachat",
			"WHISPER_BINARY": "whisper-cli", "WHISPER_MODEL": "model.bin", "GIGACHAT_AUTHORIZATION_KEY": "private",
		}
		if strings.HasPrefix(tc.name, "GIGAAM_") {
			env["SPEECH_PROVIDER"] = "gigaam"
			env["GIGAAM_BINARY"] = "transcribe"
		}
		env[tc.name] = tc.value
		_, err := loadConfig(func(name string) string { return env[name] })
		if err == nil || !strings.Contains(err.Error(), tc.name) || strings.Contains(err.Error(), "private") {
			t.Errorf("expected safe configuration error naming %s", tc.name)
		}
	}
}
