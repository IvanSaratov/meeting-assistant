package storage

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"
)

// ErrMeetingNotFound означает, что встреча отсутствует или недоступна владельцу.
var ErrMeetingNotFound = errors.New("встреча не найдена")

// StatusRecord содержит сохранённое состояние обработки и даты встречи.
type StatusRecord struct {
	MeetingID int64
	State     string
	CreatedAt time.Time
	// StateChangedAt может быть нулевым для задач, созданных до учёта времени переходов.
	StateChangedAt time.Time
	// ErrorMessage содержит причину сбоя для владельца только в состоянии failed.
	ErrorMessage string
}

// RecordingRegistration связывает полностью сохранённую запись с отправкой владельца.
type RecordingRegistration struct {
	OwnerID     int64
	DeliveryKey string
	Key         FileKey
	SHA256      [sha256.Size]byte
	Size        int64
	Format      string
}

// MetadataStore хранит метаданные встреч и задач обработки.
type MetadataStore interface {
	// Register атомарно создаёт встречу и задачу created. Повтор той же отправки возвращает прежний ID.
	Register(ctx context.Context, recording RecordingRegistration) (int64, error)
	// FileKey возвращает ключ файла встречи владельца.
	// Для отсутствующей или недоступной владельцу встречи возвращается ErrFileNotFound.
	FileKey(ctx context.Context, ownerID, meetingID int64) (FileKey, error)
	// Status читает статус встречи владельца.
	// Для чужой или отсутствующей встречи возвращается ErrMeetingNotFound.
	Status(ctx context.Context, ownerID, meetingID int64) (StatusRecord, error)
}
