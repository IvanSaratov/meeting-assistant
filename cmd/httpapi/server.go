package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

type application struct {
	handler              http.Handler
	worker               worker.Worker
	runWaveforms         func(context.Context)
	failInterruptedTasks func(context.Context) error
	cleanupTimeout       time.Duration
}

func (app *application) serve(ctx context.Context, listener net.Listener, cfg httpConfig) error {
	// До закрытия общей БД дожидаемся HTTP-запросов и обоих обработчиков.
	ctx, stop := context.WithCancel(ctx)
	var waves sync.WaitGroup
	if app.runWaveforms != nil {
		waves.Go(func() { app.runWaveforms(ctx) })
	}
	workerDone := make(chan error, 1)
	go func() {
		err := app.runWorker(ctx)
		if err != nil && errors.Is(err, ctx.Err()) {
			err = nil
		}
		stop()
		workerDone <- err
	}()

	httpErr := serveHTTP(ctx, listener, app.handler, cfg)
	stop()
	waves.Wait()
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

func serveHTTP(ctx context.Context, listener net.Listener, handler http.Handler, cfg httpConfig) error {
	if ctx.Err() != nil {
		return listener.Close()
	}

	requests, cancelRequests := context.WithCancel(context.WithoutCancel(ctx))
	var connections sync.WaitGroup
	server := &http.Server{
		Handler:           handler,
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

func (app *application) runWorker(ctx context.Context) error {
	for {
		// Run возвращается только после выхода всех обработчиков.
		err := app.worker.Run(ctx)
		if !errors.Is(err, storage.ErrDatabaseUnavailable) {
			return err
		}
		slog.Warn("database unavailable, pausing task queue")
		if err := app.recoverQueue(ctx); err != nil {
			return err
		}
		slog.Info("database available, resuming task queue")
	}
}

func (app *application) recoverQueue(ctx context.Context) error {
	delays := [...]time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second, 2 * time.Second, 5 * time.Second}
	for attempt := 0; ; attempt++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delays[min(attempt, len(delays)-1)]):
		}

		// При таймауте ожидания блокировки драйвер может вернуть ошибку отмены запроса.
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := app.failInterruptedTasks(check)
		timedOut := check.Err() == context.DeadlineExceeded
		cancel()
		if cause := ctx.Err(); cause != nil {
			return cause
		}
		if err == nil || !timedOut && !errors.Is(err, storage.ErrDatabaseUnavailable) {
			return err
		}
	}
}
