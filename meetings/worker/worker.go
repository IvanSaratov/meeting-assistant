package worker

import (
	"context"
	"errors"
)

// Worker обрабатывает задачи в фоне.
type Worker interface {
	// Run работает до отмены контекста или ошибки.
	Run(ctx context.Context) error
}

// ErrShutdownTimeout означает, что взятые задачи пришлось прервать при остановке.
var ErrShutdownTimeout = errors.New("worker shutdown timed out")

// Operation задаёт вид обработки встречи.
type Operation string

const (
	OperationTranscribe Operation = "transcribe"
	OperationSummarize  Operation = "summarize"
)

var (
	ErrInvalidOperation = errors.New("invalid meeting operation")
	ErrTaskCompleted    = errors.New("task already completed")
	ErrTaskFailed       = errors.New("failed task requires an explicit retry")
	ErrTaskNotActive    = errors.New("task attempt is no longer active")
)

// Task указывает, какую операцию выполнить и для какой встречи.
type Task struct {
	ID        int64
	MeetingID int64
	Operation Operation
	// Attempt увеличивается при каждой выдаче этой задачи воркеру.
	Attempt int64
}

// TaskQueue принимает задачи на обработку и выдаёт их воркерам.
type TaskQueue interface {
	// Enqueue возвращает ID новой или уже активной задачи.
	// Для завершённой задачи возвращает ErrTaskCompleted или ErrTaskFailed.
	Enqueue(ctx context.Context, meetingID int64, operation Operation) (int64, error)

	// Retry возвращает задачу в очередь после сбоя. Номер попытки увеличит следующий Claim.
	// Если состояние или попытка изменились, возвращает ErrTaskNotActive.
	Retry(ctx context.Context, task Task) error

	// Claim атомарно переводит одну задачу из created в processing.
	// При одновременных вызовах эту задачу получит только один исполнитель.
	Claim(ctx context.Context) (task Task, ok bool, err error)
}
