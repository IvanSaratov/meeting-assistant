package local_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker/local"
)

type queueFunc func(context.Context, string) (worker.Task, bool, error)

func (f queueFunc) Claim(ctx context.Context, namespace string) (worker.Task, bool, error) {
	return f(ctx, namespace)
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

func TestWorkerClaimsOnlyWithFreeCapacity(t *testing.T) {
	tasks := []worker.Task{
		{MeetingID: 10, FileKey: storage.FileKey{1}},
		{MeetingID: 20, FileKey: storage.FileKey{2}},
		{MeetingID: 30, FileKey: storage.FileKey{3}},
	}
	var claims, finished atomic.Int32
	queue := queueFunc(func(_ context.Context, ns string) (worker.Task, bool, error) {
		if ns != "team" {
			return worker.Task{}, false, fmt.Errorf("неверный набор данных %q", ns)
		}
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
	cancel, done := startWorker(t, queue, handle, local.Config{Namespace: "team", Concurrency: 2})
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
	if err := receive(t, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("завершение воркера: %v", err)
	}
}

func TestWorkerPollsAgainAfterEmptyQueue(t *testing.T) {
	const interval = 20 * time.Millisecond
	task := worker.Task{MeetingID: 7, FileKey: storage.FileKey{9}}
	var firstPoll time.Time
	queue := queueFunc(func(context.Context, string) (worker.Task, bool, error) {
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
	}, local.Config{Namespace: "team", Concurrency: 1, PollInterval: interval})
	if got := receive(t, started); got != task {
		t.Errorf("после пустой очереди получена задача %+v", got)
	}
	cancel()
	if err := receive(t, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("завершение воркера: %v", err)
	}
}

func TestWorkerCancelsEmptyQueueWait(t *testing.T) {
	polled := make(chan struct{}, 1)
	var polls atomic.Int32
	queue := queueFunc(func(context.Context, string) (worker.Task, bool, error) {
		if polls.Add(1) == 1 {
			polled <- struct{}{}
		}
		return worker.Task{}, false, nil
	})
	cancel, done := startWorker(t, queue, func(context.Context, worker.Task) error {
		t.Error("вызван исполнитель для пустой очереди")
		return nil
	}, local.Config{Namespace: "team", Concurrency: 3, PollInterval: time.Hour})
	receive(t, polled)
	cancel()
	if err := receive(t, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("ожидалась отмена ожидания, получено %v", err)
	}
	if n := polls.Load(); n != 1 {
		t.Errorf("при пустой очереди выполнено %d запросов до следующего опроса", n)
	}
}
