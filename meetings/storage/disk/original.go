// Пакет disk хранит оригиналы записей в выделенном каталоге.
package disk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

// OriginalStore публикует неизменяемые файлы по ключу записи.
type OriginalStore struct {
	dir string
}

var _ storage.OriginalStore = (*OriginalStore)(nil)

// NewOriginalStore открывает или создаёт доверенный каталог для оригиналов.
// Файловая система должна поддерживать жёсткие ссылки и синхронизацию каталога.
func NewOriginalStore(dir string) (*OriginalStore, error) {
	if dir == "" {
		return nil, errors.New("не задан каталог оригиналов")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	return &OriginalStore{dir: dir}, nil
}

// Put атомарно публикует оригинал или проверяет совпадение при повторе.
func (s *OriginalStore) Put(ctx context.Context, key storage.OriginalKey, src io.ReadSeeker, size int64, digest [sha256.Size]byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".upload-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, hash), src)
	if err == nil && (n != size || !bytes.Equal(hash.Sum(nil), digest[:])) {
		err = errors.New("исходный файл изменился при записи")
	}
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Link делает доступным сразу весь файл и сохраняет победителя при гонке.
	err = os.Link(tmp.Name(), filepath.Join(s.dir, key.String()))
	if errors.Is(err, os.ErrExist) {
		err = s.checkExisting(ctx, key, digest)
	}
	if err != nil {
		return err
	}
	dir, err := os.Open(s.dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (s *OriginalStore) checkExisting(ctx context.Context, key storage.OriginalKey, digest [sha256.Size]byte) error {
	r, err := s.Open(ctx, key)
	if err != nil {
		return err
	}
	defer r.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, r); err != nil {
		return err
	}
	if !bytes.Equal(hash.Sum(nil), digest[:]) {
		return storage.ErrOriginalConflict
	}
	return nil
}

// Open открывает оригинал с начала. Вызывающий код закрывает файл.
func (s *OriginalStore) Open(ctx context.Context, key storage.OriginalKey) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(s.dir, key.String()))
	if errors.Is(err, os.ErrNotExist) {
		return nil, storage.ErrOriginalNotFound
	}
	if err != nil {
		return nil, err
	}
	return f, nil
}
