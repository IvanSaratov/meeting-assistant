// Package storage определяет общий контракт для хранения оригиналов записей встреч.
package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
)

var (
	// ErrOriginalConflict означает, что ключ уже занят другим содержимым.
	ErrOriginalConflict = errors.New("под ключом отправки уже сохранён другой оригинал")
	// ErrOriginalNotFound означает, что оригинал по этому ключу отсутствует.
	ErrOriginalNotFound = errors.New("оригинал не найден")
)

// OriginalKey адресует файл одной отправки одного владельца.
type OriginalKey [sha256.Size]byte

// String возвращает шестнадцатеричное представление ключа.
func (k OriginalKey) String() string { return hex.EncodeToString(k[:]) }

// OriginalStore публикует только целые оригиналы и сохраняет их исходные байты.
type OriginalStore interface {
	// Put получает поток с позиции 0, проверенный размер и SHA-256.
	// Одновременный повтор с теми же байтами успешен, с другими даёт ErrOriginalConflict.
	Put(ctx context.Context, key OriginalKey, src io.ReadSeeker, size int64, digest [sha256.Size]byte) error
	// Open открывает оригинал для чтения или возвращает ErrOriginalNotFound.
	// Поток закрывает вызывающий код.
	Open(ctx context.Context, key OriginalKey) (io.ReadCloser, error)
}
