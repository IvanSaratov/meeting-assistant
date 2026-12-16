package local

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

// Config задаёт настройки пула одного воркера.
type Config struct {
	// Concurrency задаёт общий лимит задач всех видов. По умолчанию одна задача.
	Concurrency int
	// PollInterval задаёт паузу после пустого ответа очереди. По умолчанию одна секунда.
	PollInterval time.Duration
	// ShutdownTimeout даёт взятым задачам время на завершение. Ноль отменяет их сразу.
	ShutdownTimeout time.Duration
}

// Worker обрабатывает задачи пулом горутин. Экземпляр создаётся через NewWorker.
type Worker struct {
	queue   worker.TaskQueue
	handle  func(context.Context, worker.Task) error
	config  Config
	running sync.Mutex
}

var _ worker.Worker = (*Worker)(nil)

// NewWorker принимает очередь и обработчик. Каждая выданная задача передаётся
// обработчику, даже если во время выдачи был отменён контекст.
// Обработчик может вызываться параллельно. После сохранения результата или
// причины сбоя он возвращает nil. Возвращённая ошибка останавливает пул.
func NewWorker(queue worker.TaskQueue, handle func(context.Context, worker.Task) error, cfg Config) (*Worker, error) {
	if queue == nil || handle == nil {
		return nil, errors.New("task queue and handler are required")
	}
	if cfg.Concurrency < 0 || cfg.PollInterval < 0 || cfg.ShutdownTimeout < 0 {
		return nil, errors.New("worker settings must be non-negative")
	}
	if cfg.Concurrency == 0 {
		cfg.Concurrency = 1
	}
	if cfg.PollInterval == 0 {
		cfg.PollInterval = time.Second
	}
	return &Worker{queue: queue, handle: handle, config: cfg}, nil
}

// Run ждёт выхода всех исполнителей. При отмене сразу прекращает опрос очереди.
// Ошибка очереди или обработчика останавливает весь пул без ожидания таймаута.
func (w *Worker) Run(ctx context.Context) error {
	if w == nil || w.queue == nil {
		return errors.New("local worker is not configured")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !w.running.TryLock() {
		return errors.New("local worker is already running")
	}
	defer w.running.Unlock()

	pollCtx, stop := context.WithCancel(ctx)
	defer stop()
	taskParent := ctx
	if w.config.ShutdownTimeout > 0 {
		taskParent = context.WithoutCancel(ctx)
	}
	taskCtx, cancelTasks := context.WithCancelCause(taskParent)
	defer cancelTasks(nil)

	// Только один свободный исполнитель опрашивает очередь, в том числе когда она пуста.
	pollTurn := make(chan struct{}, 1)
	pollTurn <- struct{}{}
	var pool sync.WaitGroup
	for range w.config.Concurrency {
		pool.Add(1)
		go func() {
			defer pool.Done()
			if err := w.work(pollCtx, taskCtx, pollTurn); err != nil {
				cancelTasks(err)
				stop()
			}
		}()
	}

	<-pollCtx.Done()
	if w.config.ShutdownTimeout > 0 && taskCtx.Err() == nil {
		timer := time.AfterFunc(w.config.ShutdownTimeout, func() { cancelTasks(worker.ErrShutdownTimeout) })
		defer timer.Stop()
	}
	pool.Wait()
	if cause := context.Cause(taskCtx); cause != nil && !errors.Is(cause, context.Cause(ctx)) {
		return cause
	}
	return ctx.Err()
}

func (w *Worker) work(pollCtx, taskCtx context.Context, pollTurn chan struct{}) error {
	for {
		select {
		case <-pollCtx.Done():
			return nil
		case <-pollTurn:
		}
		task, err := w.next(pollCtx)
		if err != nil {
			if pollCtx.Err() != nil {
				return nil
			}
			return err
		}
		pollTurn <- struct{}{}
		if err := w.handle(taskCtx, task); err != nil {
			return err
		}
	}
}

func (w *Worker) next(ctx context.Context) (worker.Task, error) {
	for ctx.Err() == nil {
		task, ok, err := w.queue.Claim(ctx)
		if err != nil || ok {
			return task, err
		}
		timer := time.NewTimer(w.config.PollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	return worker.Task{}, ctx.Err()
}
