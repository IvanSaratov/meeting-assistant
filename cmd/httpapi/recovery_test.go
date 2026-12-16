package main

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

func TestWorkerRestartsAfterDatabaseOutage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		permanent := errors.New("invalid schema")
		runs, attempts := 0, 0
		app := application{
			worker: workerFunc(func(context.Context) error {
				runs++
				if runs == 1 {
					return storage.ErrDatabaseUnavailable
				}
				return permanent
			}),
			failInterruptedTasks: func(ctx context.Context) error {
				attempts++
				switch attempts {
				case 1:
					return storage.ErrDatabaseUnavailable
				case 2:
					<-ctx.Done()
					return errors.New("query canceled")
				default:
					return nil
				}
			},
		}
		start := time.Now()
		err := app.runWorker(ctx)
		if !errors.Is(err, permanent) || runs != 2 || attempts != 3 {
			t.Fatalf("worker ran %d times after %d recovery attempts: %v", runs, attempts, err)
		}
		if elapsed := time.Since(start); elapsed != 6750*time.Millisecond {
			t.Fatalf("unexpected time for three attempts including one timeout: %v", elapsed)
		}
	})
}

func TestStopDuringRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		runs := 0
		app := application{
			worker: workerFunc(func(context.Context) error {
				runs++
				return storage.ErrDatabaseUnavailable
			}),
			failInterruptedTasks: func(context.Context) error {
				t.Error("recovery started after shutdown")
				return nil
			},
		}
		done := make(chan error, 1)
		go func() { done <- app.runWorker(ctx) }()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) || runs != 1 {
			t.Fatalf("shutdown: %v, worker ran %d times", err, runs)
		}
	})
}
