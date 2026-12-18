package storage

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

// ErrMeetingNotFound — встречи с таким ID нет.
var ErrMeetingNotFound = errors.New("meeting not found")

// OperationRecord хранит состояние задачи. Если поле State пустое, задачи ещё нет.
type OperationRecord struct {
	TaskID         int64
	Attempt        int64
	State          string
	StateChangedAt time.Time
	ErrorMessage   string
	ResultKey      FileKey
}

// StatusRecord содержит данные встречи и её задач на момент чтения.
type StatusRecord struct {
	MeetingID     int64
	CreatedAt     time.Time
	OriginalKey   FileKey
	Transcription OperationRecord
	Summary       OperationRecord
	// Только List возвращает описание и лимит, с которым оно было сохранено.
	Description      string
	DescriptionLimit int
}

// RecordingRegistration хранит два разных хеша. Key вычисляем по ключу
// доставки, SHA256 — по содержимому файла.
type RecordingRegistration struct {
	Key    FileKey
	SHA256 [sha256.Size]byte
	Size   int64
}

// TaskResult связывает сохранённый текст с его описанием в списке встреч.
type TaskResult struct {
	Key         FileKey
	Description string
	// По лимиту можно определить, что настройка длины описания изменилась.
	DescriptionLimit int
}

// MetadataStore хранит сведения о встречах и ходе обработки.
type MetadataStore interface {
	// Register создаёт встречу. Повтор той же отправки возвращает прежний ID.
	Register(ctx context.Context, recording RecordingRegistration) (int64, error)
	// FileKey возвращает ключ оригинала или ErrFileNotFound, если встречи нет.
	FileKey(ctx context.Context, meetingID int64) (FileKey, error)
	// Status возвращает состояние расшифровки и выжимки или ErrMeetingNotFound.
	Status(ctx context.Context, meetingID int64) (StatusRecord, error)
	// List возвращает встречи с описаниями по убыванию даты создания и ID.
	List(ctx context.Context) ([]StatusRecord, error)
	// CompleteTask завершает текущую попытку и публикует ключ результата вместе с описанием.
	CompleteTask(ctx context.Context, task worker.Task, result TaskResult) error
	// FailTask записывает ошибку только для текущей попытки.
	FailTask(ctx context.Context, task worker.Task, reason string) error
}
