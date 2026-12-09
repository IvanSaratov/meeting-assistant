package local_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker/local"
)

func startRun(w worker.Worker, ctx context.Context) <-chan error {
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	return done
}

func TestNewWorkerConfiguration(t *testing.T) {
	empty := queueFunc(func(context.Context, string) (worker.Task, bool, error) {
		return worker.Task{}, false, nil
	})
	handle := func(context.Context, worker.Task) error { return nil }
	valid := local.Config{Namespace: "work"}
	if w, err := local.NewWorker(empty, handle, valid); w == nil || err != nil {
		t.Fatalf("параметры по умолчанию: воркер %v, ошибка %v", w, err)
	}
	for _, tc := range []struct {
		name   string
		cfg    local.Config
		queue  worker.TaskQueue
		handle func(context.Context, worker.Task) error
	}{
		{"missing_queue", valid, nil, handle},
		{"missing_handler", valid, empty, nil},
		{"blank_namespace", local.Config{Namespace: "  "}, empty, handle},
		{"nul_in_namespace", local.Config{Namespace: "a\x00b"}, empty, handle},
		{"invalid_utf8", local.Config{Namespace: "\xff"}, empty, handle},
		{"negative_limit", local.Config{Namespace: "work", Concurrency: -1}, empty, handle},
		{"negative_interval", local.Config{Namespace: "work", PollInterval: -1}, empty, handle},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := local.NewWorker(tc.queue, tc.handle, tc.cfg)
			if got != nil || err == nil {
				t.Fatalf("воркер %v, ошибка %v", got, err)
			}
		})
	}
}

func TestRunWaitsForActiveHandlerOnError(t *testing.T) {
	for _, source := range []string{"claim", "handler"} {
		t.Run(source, func(t *testing.T) {
			failure := errors.New(source)
			started, stopping, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			releaseHandler := sync.OnceFunc(func() { close(release) })
			defer releaseHandler()
			var claims atomic.Int32
			queue := queueFunc(func(ctx context.Context, _ string) (worker.Task, bool, error) {
				n := claims.Add(1)
				if n == 1 {
					return worker.Task{MeetingID: 1}, true, nil
				}
				select {
				case <-started:
				case <-ctx.Done():
					return worker.Task{}, false, ctx.Err()
				}
				if source == "claim" {
					return worker.Task{}, false, failure
				}
				return worker.Task{MeetingID: int64(n)}, true, nil
			})
			handle := func(ctx context.Context, task worker.Task) error {
				if task.MeetingID != 1 {
					return failure
				}
				close(started)
				<-ctx.Done()
				close(stopping)
				<-release
				return ctx.Err()
			}
			_, done := startWorker(t, queue, handle, local.Config{Namespace: "work", Concurrency: 2})
			receive(t, stopping)
			select {
			case err := <-done:
				t.Fatalf("Run завершился до выхода обработчика: %v", err)
			default:
			}
			releaseHandler()
			if err := receive(t, done); !errors.Is(err, failure) || claims.Load() != 2 {
				t.Fatalf("ошибка %v, запросов к очереди %d", err, claims.Load())
			}
		})
	}
}

func TestRunRejectsConcurrentStartAndAllowsRestart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered := make(chan struct{})
	failure := errors.New("повторный запуск дошёл до очереди")
	var calls atomic.Int32
	queue := queueFunc(func(ctx context.Context, _ string) (worker.Task, bool, error) {
		if calls.Add(1) == 1 {
			close(entered)
			<-ctx.Done()
			return worker.Task{}, false, ctx.Err()
		}
		return worker.Task{}, false, failure
	})
	w, err := local.NewWorker(queue, func(context.Context, worker.Task) error { return nil }, local.Config{Namespace: "work"})
	if err != nil {
		t.Fatal(err)
	}
	done := startRun(w, ctx)
	receive(t, entered)
	if err := receive(t, startRun(w, ctx)); err == nil || calls.Load() != 1 {
		t.Fatalf("параллельный запуск: ошибка %v, обращений к очереди %d", err, calls.Load())
	}
	cancel()
	if err := receive(t, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("при остановке получено %v", err)
	}
	if err := receive(t, startRun(w, context.Background())); !errors.Is(err, failure) {
		t.Fatalf("после остановки: %v", err)
	}
}

func TestRunDeliversClaimCompletedDuringCancellation(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	task := worker.Task{MeetingID: 42}
	queue := queueFunc(func(context.Context, string) (worker.Task, bool, error) {
		cancel(errors.New("приложение останавливается"))
		return task, true, nil
	})
	called := make(chan worker.Task, 1)
	handle := func(ctx context.Context, got worker.Task) error {
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Errorf("обработчик не получил отмену контекста")
		}
		called <- got
		return ctx.Err()
	}
	w, err := local.NewWorker(queue, handle, local.Config{Namespace: "work"})
	if err != nil {
		t.Fatal(err)
	}
	if err := receive(t, startRun(w, ctx)); !errors.Is(err, context.Canceled) {
		t.Fatalf("ошибка при отмене: %v", err)
	}
	if got := receive(t, called); got != task {
		t.Fatalf("исполнителю передана задача %+v, ожидалась %+v", got, task)
	}
}
