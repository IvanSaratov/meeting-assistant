package storage

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"
)

// ErrMeetingNotFound означает, что встреча отсутствует.
var ErrMeetingNotFound = errors.New("meeting not found")

// StatusRecord содержит сохранённое состояние обработки и даты встречи.
type StatusRecord struct {
	MeetingID int64
	State     string
	CreatedAt time.Time
	// StateChangedAt может быть нулевым для задач, созданных до учёта времени переходов.
	StateChangedAt time.Time
	// ErrorMessage содержит причину сбоя только в состоянии failed.
	ErrorMessage string
}

// RecordingRegistration связывает полностью сохранённую запись с ключом отправки.
type RecordingRegistration struct {
	Key    FileKey
	SHA256 [sha256.Size]byte
	Size   int64
}

// MetadataStore хранит метаданные встреч и задач обработки.
type MetadataStore interface {
	// Register атомарно создаёт встречу и задачу created. Повтор той же отправки возвращает прежний ID.
	Register(ctx context.Context, recording RecordingRegistration) (int64, error)
	// FileKey возвращает ключ файла встречи по её ID.
	FileKey(ctx context.Context, meetingID int64) (FileKey, error)
	// Status читает статус встречи по её ID.
	Status(ctx context.Context, meetingID int64) (StatusRecord, error)
}
