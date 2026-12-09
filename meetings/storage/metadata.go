package storage

import (
	"context"
	"crypto/sha256"
)

// RecordingRegistration связывает полностью сохранённую запись с отправкой владельца.
type RecordingRegistration struct {
	Namespace   string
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
	// FileKey возвращает ключ файла встречи владельца в указанном наборе данных.
	// Для отсутствующей или недоступной владельцу встречи возвращается ErrFileNotFound.
	FileKey(ctx context.Context, namespace string, ownerID, meetingID int64) (FileKey, error)
}
