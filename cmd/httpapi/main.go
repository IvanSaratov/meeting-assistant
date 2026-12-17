package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/exp/zapslog"
	"go.uber.org/zap/zapcore"

	"github.com/IvanSaratov/meeting-assistant/cmd/ui"
	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage/postgres"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker/local"
)

func main() {
	get, err := readSettings(os.Args[1:], ".env", os.Stdout)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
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
	app, err := newApplication(db, cfg, get)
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

type application struct {
	recordings           *meetings.RecordingService
	failInterruptedTasks func(context.Context) error
	worker               worker.Worker
	cleanupTimeout       time.Duration
	pollIntervals        ui.PollIntervals
}

func newApplication(db *sql.DB, cfg config, get func(string) string) (*application, error) {
	files, err := newFileStore(db, get)
	if err != nil {
		return nil, err
	}
	store := postgres.NewMetadataStore(db)
	cfg.recordings.Metadata = store
	cfg.recordings.Queue = store
	cfg.recordings.Files = files
	recordings, err := meetings.NewRecordingService(cfg.recordings)
	if err != nil {
		return nil, err
	}
	pool, err := local.NewWorker(store, recordings.HandleTask, cfg.worker)
	if err != nil {
		return nil, err
	}
	return &application{
		recordings: recordings, failInterruptedTasks: store.FailInterruptedTasks, worker: pool,
		cleanupTimeout: cfg.cleanupTimeout, pollIntervals: cfg.pollIntervals,
	}, nil
}

func (app *application) serve(ctx context.Context, listener net.Listener, cfg httpConfig) error {
	// Сервер и воркер используют один пул БД. Перед его закрытием ждём обоих.
	ctx, stop := context.WithCancel(ctx)
	workerDone := make(chan error, 1)
	go func() {
		err := app.runWorker(ctx)
		if err != nil && errors.Is(err, ctx.Err()) {
			err = nil
		}
		stop()
		workerDone <- err
	}()

	httpErr := serveHTTP(ctx, listener, handlers{recordings: app.recordings, pollIntervals: app.pollIntervals}, cfg)
	stop()
	workerErr := <-workerDone
	if errors.Is(workerErr, worker.ErrShutdownTimeout) {
		slog.Warn("worker shutdown timed out")
		// Все обработчики вышли. В processing остались только прерванные задачи.
		cleanup, cancel := context.WithTimeout(context.Background(), app.cleanupTimeout)
		defer cancel()
		if err := app.failInterruptedTasks(cleanup); err != nil {
			return errors.Join(httpErr, errors.New("cannot mark interrupted tasks on shutdown"))
		}
	} else if workerErr != nil {
		return errors.Join(httpErr, errors.New("background worker failed"))
	}
	return httpErr
}

func serveHTTP(ctx context.Context, listener net.Listener, h handlers, cfg httpConfig) error {
	if ctx.Err() != nil {
		return listener.Close()
	}

	requests, cancelRequests := context.WithCancel(context.WithoutCancel(ctx))
	var connections sync.WaitGroup
	server := &http.Server{
		Handler:           h.routes(),
		ReadHeaderTimeout: cfg.headerTimeout,
		BaseContext:       func(net.Listener) context.Context { return requests },
		ConnState: func(_ net.Conn, state http.ConnState) {
			switch state {
			case http.StateNew:
				connections.Add(1)
			case http.StateClosed, http.StateHijacked:
				connections.Done()
			}
		},
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- server.Serve(listener) }()

	var err error
	select {
	case err = <-serveDone:
	case <-ctx.Done():
		slog.Info("server stopping")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.shutdownTimeout)
		err = server.Shutdown(shutdownCtx)
		cancel()
		if serveErr := <-serveDone; !errors.Is(serveErr, http.ErrServerClosed) {
			err = errors.Join(err, serveErr)
		}
	}
	// После выхода из Serve обработчики ещё могут ждать данные от клиента или хранилища.
	cancelRequests()
	if err != nil {
		err = errors.Join(err, server.Close())
	}
	connections.Wait()
	return err
}
