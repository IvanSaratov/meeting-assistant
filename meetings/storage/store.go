// Package storage определяет интерфейсы хранения файлов и метаданных встреч.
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
	// ErrFileNotFound означает, что оригинал по этому ключу отсутствует.
	ErrFileNotFound = errors.New("original recording not found")
)

// FileKey адресует файл одной отправки одного владельца.
type FileKey [sha256.Size]byte

// String возвращает шестнадцатеричное представление ключа.
func (k FileKey) String() string { return hex.EncodeToString(k[:]) }

// FileStore публикует только целые оригиналы и сохраняет их исходные байты.
type FileStore interface {
	// Put получает поток с позиции 0, проверенный размер и SHA-256.
	// Одновременный повтор с теми же байтами успешен, с другими даёт ErrFileConflict.
	Put(ctx context.Context, key FileKey, src io.ReadSeeker, size int64, digest [sha256.Size]byte) error
	// Open открывает оригинал для чтения или возвращает ErrFileNotFound.
	// Поток закрывает вызывающий код.
	Open(ctx context.Context, key FileKey) (io.ReadCloser, error)
}
