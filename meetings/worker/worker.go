package worker

import (
	"context"
	"errors"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

// Worker обрабатывает задачи в фоне.
type Worker interface {
	// Run работает до отмены контекста или ошибки.
	Run(ctx context.Context) error
}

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
)

// Task содержит ID встречи и ключ, по которому исполнитель открывает оригинал.
type Task struct {
	MeetingID int64
	FileKey   storage.FileKey
}

// TaskQueue принимает задачи на обработку и выдаёт их воркерам.
type TaskQueue interface {
	// Enqueue возвращает ID новой или уже активной задачи.
	// Для завершённой задачи возвращает ErrTaskCompleted или ErrTaskFailed.
	Enqueue(ctx context.Context, meetingID int64, operation Operation) (int64, error)

	// Claim атомарно переводит одну задачу из created в processing.
	// При одновременных вызовах эту задачу получит только один исполнитель.
	Claim(ctx context.Context) (task Task, ok bool, err error)
}
