package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
)

var (
	// ErrDatabaseUnavailable означает временную потерю связи с базой данных.
	ErrDatabaseUnavailable = errors.New("database temporarily unavailable")
	// ErrFileConflict — под тем же ключом уже хранится другой файл.
	ErrFileConflict = errors.New("delivery key already refers to a different file")
	// ErrFileNotFound — по этому ключу нет файла.
	ErrFileNotFound = errors.New("file not found")
)

// FileKey — ключ оригинала записи, расшифровки или выжимки.
type FileKey [sha256.Size]byte

// String возвращает шестнадцатеричное представление ключа.
func (k FileKey) String() string { return hex.EncodeToString(k[:]) }

// FileStore хранит неизменяемые файлы встречи.
type FileStore interface {
	// Put ожидает, что src перемотан в начало, а размер и SHA-256 уже известны.
	// Если под тем же ключом лежат другие данные, вернёт ErrFileConflict.
	Put(ctx context.Context, key FileKey, src io.ReadSeeker, size int64, digest [sha256.Size]byte) error
	// Check возвращает ErrFileNotFound, если файла нет. Содержимое не читает.
	Check(ctx context.Context, key FileKey) error
	// Open возвращает поток для чтения или ErrFileNotFound. Поток нужно закрыть.
	Open(ctx context.Context, key FileKey) (io.ReadCloser, error)
}
