// Package local выполняет задачи встреч в процессе приложения.
package local

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

// Config задаёт область очереди и настройки пула одного воркера.
type Config struct {
	Namespace string
	// Concurrency ограничивает число одновременно обрабатываемых встреч. По умолчанию одна.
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
// Обработчик может вызываться параллельно и сам сохраняет результат задачи.
// Возвращённая им ошибка останавливает Run.
func NewWorker(queue worker.TaskQueue, handle func(context.Context, worker.Task) error, cfg Config) (*Worker, error) {
	if queue == nil || handle == nil {
		return nil, errors.New("требуются очередь и функция обработки задачи")
	}
	if strings.TrimSpace(cfg.Namespace) == "" || !utf8.ValidString(cfg.Namespace) || strings.ContainsRune(cfg.Namespace, 0) {
		return nil, errors.New("требуется имя набора данных в UTF-8 без нулевых символов")
	}
	if cfg.Concurrency < 0 || cfg.PollInterval < 0 {
		return nil, errors.New("лимит параллелизма и интервал опроса должны быть неотрицательными")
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
// очереди либо обработчика отменяет контекст пула. После выхода Run можно вызвать снова.
func (w *Worker) Run(ctx context.Context) error {
	if w == nil || w.queue == nil {
		return errors.New("локальный воркер не настроен")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !w.running.TryLock() {
		return errors.New("локальный воркер уже запущен")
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
	if err := ctx.Err(); err != nil {
		return err
	}
	return context.Cause(poolCtx)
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
		task, ok, err := w.queue.Claim(ctx, w.config.Namespace)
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
