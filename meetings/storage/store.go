package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
)

var (
	// ErrFileConflict означает, что ключ уже занят другим содержимым.
	ErrFileConflict = errors.New("delivery key already refers to a different file")
	// ErrFileNotFound означает, что файл по этому ключу отсутствует.
	ErrFileNotFound = errors.New("file not found")
)

// FileKey адресует оригинал записи, расшифровку или выжимку.
type FileKey [sha256.Size]byte

// String возвращает шестнадцатеричное представление ключа.
func (k FileKey) String() string { return hex.EncodeToString(k[:]) }

// FileStore хранит неизменяемые файлы встречи.
type FileStore interface {
	// Put получает поток с позиции 0, проверенный размер и SHA-256.
	Put(ctx context.Context, key FileKey, src io.ReadSeeker, size int64, digest [sha256.Size]byte) error
	// Check проверяет наличие файла без чтения содержимого. Если файла нет, возвращает ErrFileNotFound.
	Check(ctx context.Context, key FileKey) error
	// Open открывает файл для чтения или возвращает ErrFileNotFound.
	Open(ctx context.Context, key FileKey) (io.ReadCloser, error)
}
