package worker

import (
	"context"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

// Worker обрабатывает задачи в фоне.
type Worker interface {
	// Run работает до отмены контекста или ошибки.
	Run(ctx context.Context) error
}

// Task содержит ID встречи и ключ, по которому исполнитель открывает оригинал.
type Task struct {
	MeetingID int64
	FileKey   storage.FileKey
}

// TaskQueue выдаёт задачи, сохранённые при регистрации встреч.
type TaskQueue interface {
	// Claim должен атомарно переводить одну задачу из created в processing
	// и возвращает её статус. При одновременных вызовах
	// эту задачу получит только один исполнитель.
	Claim(ctx context.Context) (task Task, ok bool, err error)
}
