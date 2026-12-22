package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	"go.uber.org/zap"
	"go.uber.org/zap/exp/zapslog"
	"go.uber.org/zap/zapcore"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech/gigaam"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage/postgres"
	"github.com/IvanSaratov/meeting-assistant/meetings/waveform"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker/local"
)

func main() {
	if len(os.Args) > 1 {
		const help = "Запуск httpapi без аргументов. Задайте DATABASE_URL и другие настройки в окружении или .env. Пример в .env.example."
		if len(os.Args) == 2 && (os.Args[1] == "--help" || os.Args[1] == "-h") {
			fmt.Println(help)
			return
		}
		fmt.Fprintln(os.Stderr, help)
		os.Exit(2)
	}
	get, err := readEnv(".env")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	logger, err := newLogger(os.Stderr, get("LOG_LEVEL"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	slog.SetDefault(logger)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err = run(ctx, get, postgres.Open, net.Listen)
	stop()
	if err != nil {
		slog.Error("HTTP server failed", "error", err)
		os.Exit(1)
	}
	slog.Info("server stopped")
}

func newLogger(out io.Writer, level string) (*slog.Logger, error) {
	minimum, err := zapcore.ParseLevel(level)
	if err != nil || minimum > zapcore.ErrorLevel {
		return nil, errors.New("для LOG_LEVEL выберите debug, info, warn или error")
	}
	cfg := zap.NewProductionEncoderConfig()
	cfg.TimeKey = "time"
	cfg.EncodeTime = zapcore.RFC3339NanoTimeEncoder
	cfg.EncodeLevel = zapcore.CapitalLevelEncoder
	core := zapcore.NewCore(zapcore.NewJSONEncoder(cfg), zapcore.Lock(zapcore.AddSync(out)), minimum)
	return slog.New(zapslog.NewHandler(core, zapslog.AddStacktraceAt(slog.LevelError+1))), nil
}

func run(
	ctx context.Context, get func(string) string,
	openDB func(context.Context, postgres.Config) (*sql.DB, error),
	listen func(string, string) (net.Listener, error),
) error {
	cfg, err := loadConfig(get)
	if err != nil {
		return err
	}
	db, err := openDB(ctx, cfg.database)
	if err != nil {
		return fmt.Errorf("open PostgreSQL using DATABASE_URL: %w", err)
	}
	defer db.Close()
	cfg.recordings.Files, err = newFileStore(db, get)
	if err != nil {
		return err
	}
	if client, ok := cfg.recordings.Speech.(gigaam.Client); ok {
		if session := client.NewSession(cfg.recordings.TempDir); session != nil {
			defer session.Close()
			cfg.recordings.Speech = session
		}
	}
	app, err := newApplication(db, cfg)
	if err != nil {
		return err
	}
	listener, err := listen("tcp", cfg.http.addr)
	if err != nil {
		return errors.New("cannot listen on HTTP_ADDR")
	}
	// Пока порт занят, повторный запуск не должен прерывать активные задачи.
	if err := app.failInterruptedTasks(ctx); err != nil {
		closeErr := listener.Close()
		if ctx.Err() != nil {
			return closeErr
		}
		return errors.New("cannot recover interrupted tasks")
	}
	slog.Info("HTTP server listening", "addr", listener.Addr().String())
	return app.serve(ctx, listener, cfg.http)
}

func newApplication(db *sql.DB, cfg config) (*application, error) {
	store := postgres.NewMetadataStore(db)
	cfg.recordings.Metadata = store
	cfg.recordings.Queue = store
	recordings, err := meetings.NewRecordingService(cfg.recordings)
	if err != nil {
		return nil, err
	}
	pool, err := local.NewWorker(store, recordings.HandleTask, cfg.worker)
	if err != nil {
		return nil, err
	}
	waves := waveform.Worker{
		Store:         store,
		OpenRecording: recordings.OpenRecording,
		TempDir:       cfg.recordings.TempDir,
		PollInterval:  cfg.worker.PollInterval,
	}
	return &application{
		handler:              handlers{recordings: recordings, readWaveform: store.Waveform, pollIntervals: cfg.pollIntervals}.routes(),
		worker:               pool,
		runWaveforms:         waves.Run,
		failInterruptedTasks: store.FailInterruptedTasks,
		cleanupTimeout:       cfg.cleanupTimeout,
	}, nil
}
