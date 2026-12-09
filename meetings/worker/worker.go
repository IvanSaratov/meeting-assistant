// Package worker определяет интерфейсы фоновой обработки встреч.
package worker

import (
	"context"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

// Worker обрабатывает задачи в фоне. Приложение само запускает Run.
type Worker interface {
	// Run работает до отмены контекста или ошибки. При отмене прекращает брать
	// задачи и возвращает ctx.Err() после остановки своих исполнителей.
	Run(ctx context.Context) error
}

// Task содержит ID встречи и ключ, по которому исполнитель открывает оригинал.
type Task struct {
	MeetingID int64
	FileKey   storage.FileKey
}

// TaskQueue выдаёт задачи, сохранённые при регистрации встреч.
type TaskQueue interface {
	// Claim атомарно переводит одну задачу из created в processing в указанном
	// наборе данных и возвращает её с ok == true. При одновременных вызовах
	// эту задачу получит только один исполнитель. Если ожидающих задач нет,
	// возвращает Task{}, false, nil. При ошибке ok == false.
	Claim(ctx context.Context, namespace string) (task Task, ok bool, err error)
}
