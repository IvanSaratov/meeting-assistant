package local_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker/local"
)

type queueFunc func(context.Context) (worker.Task, bool, error)

func (f queueFunc) Claim(ctx context.Context) (worker.Task, bool, error) {
	return f(ctx)
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("истекло время ожидания воркера")
		var zero T
		return zero
	}
}

func startRun(w worker.Worker, ctx context.Context) <-chan error {
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	return done
}

func waitForExit(t *testing.T, done <-chan error, want error) {
	t.Helper()
	if err := receive(t, done); !errors.Is(err, want) {
		t.Fatalf("Run вернул %v, ожидалось %v", err, want)
	}
}

func startWorker(t *testing.T, q worker.TaskQueue, handle func(context.Context, worker.Task) error, cfg local.Config) (context.CancelFunc, <-chan error) {
	t.Helper()
	w, err := local.NewWorker(q, handle, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return cancel, startRun(w, ctx)
}

func TestNewWorkerConfiguration(t *testing.T) {
	empty := queueFunc(func(context.Context) (worker.Task, bool, error) {
		return worker.Task{}, false, nil
	})
	handle := func(context.Context, worker.Task) error { return nil }
	valid := local.Config{}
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
		{"negative_limit", local.Config{Concurrency: -1}, empty, handle},
		{"negative_interval", local.Config{PollInterval: -1}, empty, handle},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := local.NewWorker(tc.queue, tc.handle, tc.cfg)
			if got != nil || err == nil {
				t.Fatalf("воркер %v, ошибка %v", got, err)
			}
		})
	}
}

func TestWorkerClaimsOnlyWithFreeCapacity(t *testing.T) {
	tasks := []worker.Task{
		{MeetingID: 10, FileKey: storage.FileKey{1}},
		{MeetingID: 20, FileKey: storage.FileKey{2}},
		{MeetingID: 30, FileKey: storage.FileKey{3}},
	}
	var claims, finished atomic.Int32
	queue := queueFunc(func(context.Context) (worker.Task, bool, error) {
		n := claims.Add(1)
		if n > int32(len(tasks)) {
			return worker.Task{}, false, nil
		}
		if n-finished.Load() > 2 {
			t.Error("воркер забрал задачу до освобождения исполнителя")
		}
		return tasks[n-1], true, nil
	})
	started := make(chan worker.Task, len(tasks))
	release := make(chan struct{}, 1)
	handle := func(ctx context.Context, task worker.Task) error {
		started <- task
		select {
		case <-release:
			finished.Add(1)
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	cancel, done := startWorker(t, queue, handle, local.Config{Concurrency: 2})
	first, second := receive(t, started), receive(t, started)
	if first.MeetingID > second.MeetingID {
		first, second = second, first
	}
	if first != tasks[0] || second != tasks[1] {
		t.Fatalf("первые задачи: %+v, %+v", first, second)
	}
	if n := claims.Load(); n != 2 {
		t.Fatalf("для двух занятых исполнителей очередь вызвана %d раз", n)
	}
	release <- struct{}{}
	if got := receive(t, started); got != tasks[2] {
		t.Fatalf("после освобождения места получена задача %+v", got)
	}
	cancel()
	waitForExit(t, done, context.Canceled)
}

func TestWorkerPollsAgainAfterEmptyQueue(t *testing.T) {
	const interval = 20 * time.Millisecond
	task := worker.Task{MeetingID: 7, FileKey: storage.FileKey{9}}
	var firstPoll time.Time
	queue := queueFunc(func(context.Context) (worker.Task, bool, error) {
		if firstPoll.IsZero() {
			firstPoll = time.Now()
			return worker.Task{}, false, nil
		}
		if elapsed := time.Since(firstPoll); elapsed < interval {
			t.Errorf("повторный опрос через %v при интервале %v", elapsed, interval)
		}
		return task, true, nil
	})
	started := make(chan worker.Task, 1)
	cancel, done := startWorker(t, queue, func(ctx context.Context, task worker.Task) error {
		started <- task
		<-ctx.Done()
		return ctx.Err()
	}, local.Config{Concurrency: 1, PollInterval: interval})
	if got := receive(t, started); got != task {
		t.Errorf("после пустой очереди получена задача %+v", got)
	}
	cancel()
	waitForExit(t, done, context.Canceled)
}

func TestWorkerCancelsEmptyQueueWait(t *testing.T) {
	polled := make(chan struct{}, 1)
	var polls atomic.Int32
	queue := queueFunc(func(context.Context) (worker.Task, bool, error) {
		if polls.Add(1) == 1 {
			polled <- struct{}{}
		}
		return worker.Task{}, false, nil
	})
	cancel, done := startWorker(t, queue, func(context.Context, worker.Task) error {
		t.Error("вызван исполнитель для пустой очереди")
		return nil
	}, local.Config{Concurrency: 3, PollInterval: time.Hour})
	receive(t, polled)
	cancel()
	waitForExit(t, done, context.Canceled)
	if n := polls.Load(); n != 1 {
		t.Errorf("при пустой очереди выполнено %d запросов до следующего опроса", n)
	}
}

func TestRunWaitsForActiveHandlerOnError(t *testing.T) {
	for _, source := range []string{"claim", "handler"} {
		t.Run(source, func(t *testing.T) {
			failure := errors.New(source)
			started := make(chan struct{})
			stopping := make(chan struct{})
			release := make(chan struct{}, 1)
			defer close(release)
			var claims atomic.Int32
			queue := queueFunc(func(ctx context.Context) (worker.Task, bool, error) {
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
			_, done := startWorker(t, queue, handle, local.Config{Concurrency: 2})
			receive(t, stopping)
			select {
			case err := <-done:
				t.Fatalf("Run завершился до выхода обработчика: %v", err)
			default:
			}
			release <- struct{}{}
			waitForExit(t, done, failure)
			if n := claims.Load(); n != 2 {
				t.Fatalf("запросов к очереди %d, ожидалось 2", n)
			}
		})
	}
}

func TestRunRejectsConcurrentStartAndAllowsRestart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered := make(chan struct{})
	failure := errors.New("restarted worker reached the queue")
	var calls atomic.Int32
	queue := queueFunc(func(ctx context.Context) (worker.Task, bool, error) {
		if calls.Add(1) == 1 {
			close(entered)
			<-ctx.Done()
			return worker.Task{}, false, ctx.Err()
		}
		return worker.Task{}, false, failure
	})
	w, err := local.NewWorker(queue, func(context.Context, worker.Task) error { return nil }, local.Config{})
	if err != nil {
		t.Fatal(err)
	}
	done := startRun(w, ctx)
	receive(t, entered)
	if err := receive(t, startRun(w, ctx)); err == nil || calls.Load() != 1 {
		t.Fatalf("параллельный запуск: ошибка %v, обращений к очереди %d", err, calls.Load())
	}
	cancel()
	waitForExit(t, done, context.Canceled)
	waitForExit(t, startRun(w, context.Background()), failure)
}

func TestRunDeliversClaimCompletedDuringCancellation(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	task := worker.Task{MeetingID: 42}
	queue := queueFunc(func(context.Context) (worker.Task, bool, error) {
		cancel(errors.New("application is shutting down"))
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
	w, err := local.NewWorker(queue, handle, local.Config{})
	if err != nil {
		t.Fatal(err)
	}
	waitForExit(t, startRun(w, ctx), context.Canceled)
	if got := receive(t, called); got != task {
		t.Fatalf("исполнителю передана задача %+v, ожидалась %+v", got, task)
	}
}
