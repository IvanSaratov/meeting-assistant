package local_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker/local"
)

type queueFunc func(context.Context) (worker.Task, bool, error)

func (queueFunc) Enqueue(context.Context, int64, worker.Operation) (int64, error) {
	panic("unexpected Enqueue call from worker")
}

func (queueFunc) Retry(context.Context, worker.Task) error {
	panic("unexpected Retry call from worker")
}

func (f queueFunc) Claim(ctx context.Context) (worker.Task, bool, error) {
	return f(ctx)
}

type memoryQueue struct {
	mu    sync.Mutex
	tasks []worker.Task
	next  int
}

func (q *memoryQueue) Enqueue(ctx context.Context, meetingID int64, operation worker.Operation) (int64, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	for _, task := range q.tasks {
		if task.MeetingID == meetingID && task.Operation == operation {
			return task.ID, nil
		}
	}
	id := int64(len(q.tasks) + 1)
	q.tasks = append(q.tasks, worker.Task{ID: id, MeetingID: meetingID, Operation: operation})
	return id, nil
}

func (*memoryQueue) Retry(context.Context, worker.Task) error {
	panic("unexpected Retry call from worker")
}

func (q *memoryQueue) Claim(ctx context.Context) (worker.Task, bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if err := ctx.Err(); err != nil || q.next == len(q.tasks) {
		return worker.Task{}, false, err
	}
	task := q.tasks[q.next]
	task.Attempt = 1
	q.next++
	return task, true, nil
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for the worker")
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
		t.Fatalf("Run returned %v, want %v", err, want)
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
		t.Fatalf("NewWorker with default settings returned %v, %v", w, err)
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
		{"negative_shutdown_timeout", local.Config{ShutdownTimeout: -1}, empty, handle},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := local.NewWorker(tc.queue, tc.handle, tc.cfg)
			if got != nil || err == nil {
				t.Fatalf("NewWorker returned %v, %v for invalid configuration", got, err)
			}
		})
	}
}

func TestWorkerDeliversBothOperationsForOneMeeting(t *testing.T) {
	const meetingID = 42
	var queue worker.TaskQueue = &memoryQueue{}
	want := make(map[int64]worker.Operation)
	for _, operation := range []worker.Operation{worker.OperationTranscribe, worker.OperationSummarize} {
		id, err := queue.Enqueue(context.Background(), meetingID, operation)
		if err != nil {
			t.Fatal(err)
		}
		want[id] = operation
	}

	started := make(chan worker.Task, 2)
	cancel, done := startWorker(t, queue, func(ctx context.Context, task worker.Task) error {
		started <- task
		<-ctx.Done()
		return ctx.Err()
	}, local.Config{Concurrency: 2})
	for range 2 {
		task := receive(t, started)
		if operation, ok := want[task.ID]; !ok || task.MeetingID != meetingID || task.Operation != operation || task.Attempt != 1 {
			t.Fatalf("unexpected task %+v, remaining operations %v", task, want)
		}
		delete(want, task.ID)
	}
	cancel()
	waitForExit(t, done, context.Canceled)
}

func TestWorkerClaimsOnlyWithFreeCapacity(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		checkWorkerCapacity(t, local.Config{}, 1)
	})
	t.Run("shared by both operations", func(t *testing.T) {
		checkWorkerCapacity(t, local.Config{Concurrency: 2}, 2)
	})
}

func checkWorkerCapacity(t *testing.T, cfg local.Config, limit int32) {
	tasks := []worker.Task{
		{ID: 1, MeetingID: 10, Operation: worker.OperationTranscribe},
		{ID: 2, MeetingID: 20, Operation: worker.OperationSummarize},
		{ID: 3, MeetingID: 30, Operation: worker.OperationTranscribe},
	}
	var claims, finished atomic.Int32
	queue := queueFunc(func(context.Context) (worker.Task, bool, error) {
		n := claims.Add(1)
		if n > int32(len(tasks)) {
			return worker.Task{}, false, nil
		}
		if n-finished.Load() > limit {
			t.Error("worker claimed a task while all handlers were busy")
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
	cancel, done := startWorker(t, queue, handle, cfg)
	active := make(map[worker.Task]bool)
	for range limit {
		active[receive(t, started)] = true
	}
	for _, task := range tasks[:limit] {
		if !active[task] {
			t.Fatalf("expected task %+v among active tasks %v", task, active)
		}
	}
	if n := claims.Load(); n != limit {
		t.Fatalf("queue polled %d times with all handlers busy, want %d", n, limit)
	}
	release <- struct{}{}
	if got := receive(t, started); got != tasks[limit] {
		t.Fatalf("unexpected task after a handler became available: %+v", got)
	}
	cancel()
	waitForExit(t, done, context.Canceled)
}

func TestWorkerPollsAgainAfterEmptyQueue(t *testing.T) {
	const interval = 20 * time.Millisecond
	task := worker.Task{ID: 9, MeetingID: 7, Operation: worker.OperationSummarize}
	var firstPoll time.Time
	queue := queueFunc(func(context.Context) (worker.Task, bool, error) {
		if firstPoll.IsZero() {
			firstPoll = time.Now()
			return worker.Task{}, false, nil
		}
		if elapsed := time.Since(firstPoll); elapsed < interval {
			t.Errorf("polled again after %v, want at least %v", elapsed, interval)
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
		t.Errorf("unexpected task after an empty poll: %+v", got)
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
		t.Error("handler called with an empty queue")
		return nil
	}, local.Config{Concurrency: 3, PollInterval: time.Hour, ShutdownTimeout: time.Hour})
	receive(t, polled)
	cancel()
	waitForExit(t, done, context.Canceled)
	if n := polls.Load(); n != 1 {
		t.Errorf("empty queue polled %d times before cancellation, want 1", n)
	}
}

func TestShutdownFinishesClaimedTasksWithoutTakingMore(t *testing.T) {
	q := &memoryQueue{tasks: []worker.Task{{ID: 1}, {ID: 2}, {ID: 3}}}
	started := make(chan int64, 3)
	release := make(chan struct{})
	handle := func(ctx context.Context, task worker.Task) error {
		started <- task.ID
		select {
		case <-release:
		case <-ctx.Done():
		}
		if err := ctx.Err(); err != nil {
			t.Errorf("task %d canceled during grace period: %v", task.ID, err)
		}
		return nil
	}
	cancel, done := startWorker(t, q, handle, local.Config{Concurrency: 2, ShutdownTimeout: time.Second})
	receive(t, started)
	receive(t, started)
	cancel()
	close(release)
	waitForExit(t, done, context.Canceled)
	if q.next != 2 {
		t.Fatalf("claimed %d tasks, want 2", q.next)
	}
}

func TestShutdownCancelsOverdueTaskAndWaitsForExit(t *testing.T) {
	const timeout = 30 * time.Millisecond
	q := &memoryQueue{tasks: []worker.Task{{ID: 1}, {ID: 2}}}
	started := make(chan struct{})
	stopping := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	cancel, done := startWorker(t, q, func(ctx context.Context, task worker.Task) error {
		close(started)
		<-ctx.Done()
		close(stopping)
		<-release
		return ctx.Err()
	}, local.Config{ShutdownTimeout: timeout})
	receive(t, started)
	before := time.Now()
	cancel()
	receive(t, stopping)
	if elapsed := time.Since(before); elapsed < timeout {
		t.Fatalf("task canceled after %v, want at least %v", elapsed, timeout)
	}
	select {
	case err := <-done:
		t.Fatalf("worker returned before handler exit: %v", err)
	default:
	}
	release <- struct{}{}
	waitForExit(t, done, worker.ErrShutdownTimeout)
	if q.next != 1 {
		t.Fatalf("claimed %d tasks, want 1", q.next)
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
					return worker.Task{ID: 11, MeetingID: 1, Operation: worker.OperationTranscribe}, true, nil
				}
				select {
				case <-started:
				case <-ctx.Done():
					return worker.Task{}, false, ctx.Err()
				}
				if source == "claim" {
					return worker.Task{}, false, failure
				}
				return worker.Task{ID: 12, MeetingID: int64(n), Operation: worker.OperationSummarize}, true, nil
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
			cancel, done := startWorker(t, queue, handle, local.Config{Concurrency: 2, ShutdownTimeout: time.Hour})
			receive(t, stopping)
			if source == "handler" {
				// Ошибка уже остановила пул. Отмена при ожидании второго обработчика
				// не должна скрывать причину остановки.
				cancel()
			}
			select {
			case err := <-done:
				t.Fatalf("Run returned before the handler exited: %v", err)
			default:
			}
			release <- struct{}{}
			waitForExit(t, done, failure)
			if n := claims.Load(); n != 2 {
				t.Fatalf("queue polled %d times, want 2", n)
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
		t.Fatalf("concurrent Run returned %v after %d queue calls", err, calls.Load())
	}
	cancel()
	waitForExit(t, done, context.Canceled)
	waitForExit(t, startRun(w, context.Background()), failure)
}

func TestRunDeliversClaimCompletedDuringCancellation(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	task := worker.Task{ID: 8, MeetingID: 42, Operation: worker.OperationTranscribe}
	queue := queueFunc(func(context.Context) (worker.Task, bool, error) {
		cancel(errors.New("application is shutting down"))
		return task, true, nil
	})
	called := make(chan worker.Task, 1)
	handle := func(ctx context.Context, got worker.Task) error {
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Errorf("handler context was not canceled")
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
		t.Fatalf("handler received task %+v, want %+v", got, task)
	}
}
