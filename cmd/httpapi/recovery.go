package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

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
