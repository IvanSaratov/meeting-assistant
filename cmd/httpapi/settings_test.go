package main

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSettingsPriority(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, key := range []string{"WORKER_POLL_INTERVAL", "SPEECH_TIMEOUT", "GIGACHAT_MODEL", "RECORDING_MAX_MB", "RECORDING_MAX_BYTES", "S3_USE_PATH_STYLE"} {
		t.Setenv(key, "")
		os.Unsetenv(key)
	}
	t.Setenv("HTTP_CONFIG", "missing.json")
	t.Setenv("HTTP_ADDR", ":9000")
	t.Setenv("LLM_TIMEOUT", "bad")
	t.Setenv("GIGACHAT_AUTHORIZATION_KEY", "")
	const data = `{"worker_poll_interval":"4m","recording_max_mb":12,"speech_timeout":"1h","s3_use_path_style":true,"gigachat_model":"from-json"}`
	if err := os.WriteFile("server.json", []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	const env = "HTTP_ADDR=:9001\nGIGACHAT_MODEL=from-file\nSPEECH_TIMEOUT=5s\nGIGACHAT_AUTHORIZATION_KEY=private\n"
	if err := os.WriteFile(".env", []byte(env), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--config", "server.json", "--llm-timeout=1h", "--s3-use-path-style=false"}
	get, err := readSettings(args, ".env", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"HTTP_ADDR": ":9000", "LLM_TIMEOUT": "1h", "SPEECH_TIMEOUT": "5s", "WORKER_POLL_INTERVAL": "4m",
		"GIGACHAT_AUTHORIZATION_KEY": "", "GIGACHAT_MODEL": "from-file", "RECORDING_MAX_MB": "12", "S3_USE_PATH_STYLE": "false",
	}
	for key, value := range want {
		if get(key) != value {
			t.Errorf("unexpected value for %s", key)
		}
	}
	t.Setenv("HTTP_CONFIG", "server.json")
	get, err = readSettings(nil, ".env", io.Discard)
	if err != nil || get("S3_USE_PATH_STYLE") != "true" {
		t.Fatalf("expected JSON from HTTP_CONFIG, got %v", err)
	}
}

func TestRecordingLimitPriority(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("DATABASE_URL", "host=test")
	t.Setenv("SPEECH_PROVIDER", "off")
	t.Setenv("LLM_PROVIDER", "off")
	t.Setenv("RECORDING_MAX_MB", "")
	os.Unsetenv("RECORDING_MAX_MB")
	t.Setenv("RECORDING_MAX_BYTES", "500")
	if err := os.WriteFile("server.json", []byte(`{"recording_max_mb":256}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".env", []byte("RECORDING_MAX_MB=2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(want int64, flags ...string) {
		t.Helper()
		get, err := readSettings(append([]string{"--config=server.json"}, flags...), ".env", io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := loadConfig(get)
		if err != nil || cfg.recordings.MaxBytes != want {
			t.Fatalf("got %d bytes, %v, want %d", cfg.recordings.MaxBytes, err, want)
		}
	}
	check(500)
	check(3<<20, "--recording-max-mb=3")
	check(0, "--recording-max-mb=")
	t.Setenv("RECORDING_MAX_MB", "1")
	check(1 << 20)
}

func TestServerFlags(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("DATABASE_URL", "host=test")
	t.Setenv("PGPASSWORD", "private")
	args := []string{
		"--config=", "--http-shutdown-timeout=1h", "--worker-poll-interval=5s", "--llm-timeout=4m",
		"--worker-cleanup-timeout=1m30s", "--recording-max-mb=3", "--meeting-description-length=55",
		"--ui-status-poll-interval=250ms", "--ui-list-poll-interval=10s", "--speech-provider=off", "--llm-provider=off",
	}
	get, err := readSettings(args, ".env", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(get)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.http.shutdownTimeout != time.Hour || cfg.worker.PollInterval != 5*time.Second ||
		cfg.recordings.LLMTimeout != 4*time.Minute || cfg.cleanupTimeout != 90*time.Second ||
		cfg.pollIntervals.Status != 250*time.Millisecond || cfg.pollIntervals.List != 10*time.Second ||
		cfg.recordings.MaxBytes != 3<<20 || cfg.recordings.DescriptionLength != 55 || cfg.database.Password != "private" {
		t.Fatal("server flags or database password ignored")
	}
}

func TestSettingsErrorsHideValues(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("HTTP_CONFIG", "")
	for _, data := range []string{
		`{"pgpassword":"private"}`, `{"gigachat_authorization_key":"private"}`, `{"s3_access_key_id":"private"}`,
		`{"s3_secret_access_key":"private"}`, `{"s3_session_token":"private"}`, `{"unknown":"private"}`,
		`{"database_url":"postgres://user:private@db/meetings"}`, `{"database_url":"postgres://db/meetings?password=private"}`,
		`{"http_addr":null}`, `{"worker_concurrency":{}}`, `{"private"`, `null`,
	} {
		if err := os.WriteFile("server.json", []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := readSettings([]string{"--config", "server.json"}, ".env", io.Discard)
		if err == nil || strings.Contains(err.Error(), "private") {
			t.Errorf("expected a safe error for %s", data)
		}
	}
	for _, arg := range []string{
		"--pgpassword=private", "--gigachat-authorization-key=private", "--s3-secret-access-key=private",
		"--database-url=postgres://user:private@db", "--config=private", "--s3-use-path-style=private", "private",
	} {
		var output bytes.Buffer
		_, err := readSettings([]string{arg}, ".env", &output)
		if err == nil || strings.Contains(err.Error()+output.String(), "private") {
			t.Errorf("expected a safe error for %s", arg)
		}
	}
}

func TestServerHelp(t *testing.T) {
	t.Setenv("HTTP_CONFIG", "missing.json")
	t.Setenv("PGPASSWORD", "private")
	var output bytes.Buffer
	_, err := readSettings([]string{"--help"}, "missing.env", &output)
	if !errors.Is(err, flag.ErrHelp) || !strings.Contains(output.String(), "gigachat-model") || strings.Contains(output.String(), "private") {
		t.Fatal("expected help without reading configuration or showing secrets")
	}
}
