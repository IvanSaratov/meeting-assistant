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
	if cfg.Concurrency < 0 || cfg.PollInterval < 0 {
		return nil, errors.New("concurrency and poll interval must be non-negative")
	}
	if cfg.Concurrency == 0 {
		cfg.Concurrency = 1
	}
	if cfg.PollInterval == 0 {
		cfg.PollInterval = time.Second
	}
	return &Worker{queue: queue, handle: handle, config: cfg}, nil
}

// Run блокируется до остановки всех исполнителей. Отмена контекста или ошибка
// очереди либо обработчика отменяет контекст пула.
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

	poolCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	// Только один свободный исполнитель опрашивает очередь, в том числе когда она пуста.
	pollTurn := make(chan struct{}, 1)
	pollTurn <- struct{}{}
	var pool sync.WaitGroup
	for range w.config.Concurrency {
		pool.Add(1)
		go func() {
			defer pool.Done()
			stop(w.work(poolCtx, pollTurn))
		}()
	}
	pool.Wait()
	// Внешняя отмена во время остановки не должна скрыть первую ошибку пула.
	cause := context.Cause(poolCtx)
	if err := ctx.Err(); err != nil && errors.Is(cause, context.Cause(ctx)) {
		return err
	}
	return cause
}

func (w *Worker) work(ctx context.Context, pollTurn chan struct{}) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-pollTurn:
		}
		task, err := w.next(ctx)
		if err != nil {
			return err
		}
		pollTurn <- struct{}{}
		if err := w.handle(ctx, task); err != nil {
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
