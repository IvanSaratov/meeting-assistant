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

// FileStore хранит неизменяемые файлы в одном каталоге.
type FileStore struct {
	dir string
}

var _ storage.FileStore = (*FileStore)(nil)

// NewFileStore создаёт каталог, если его ещё нет. Каталог должен быть доверенным.
// Файловая система должна поддерживать жёсткие ссылки и синхронизацию каталога.
func NewFileStore(dir string) (*FileStore, error) {
	if dir == "" {
		return nil, errors.New("recording directory is required")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	return &FileStore{dir: dir}, nil
}

// Put атомарно публикует файл или проверяет совпадение при повторе.
func (s *FileStore) Put(ctx context.Context, key storage.FileKey, src io.ReadSeeker, size int64, digest [sha256.Size]byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".upload-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = copyVerified(tmp, src, size, digest)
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
	// Link не перезапишет файл, если другой запрос успел сохранить его первым.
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

func copyVerified(dst io.Writer, src io.Reader, size int64, digest [sha256.Size]byte) error {
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, hash), src)
	if err != nil {
		return err
	}
	if n != size || !bytes.Equal(hash.Sum(nil), digest[:]) {
		return errors.New("source file changed during write")
	}
	return nil
}

func (s *FileStore) checkExisting(ctx context.Context, key storage.FileKey, digest [sha256.Size]byte) error {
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
		return storage.ErrFileConflict
	}
	return nil
}

// Check проверяет, можно ли открыть файл для чтения.
func (s *FileStore) Check(ctx context.Context, key storage.FileKey) error {
	file, err := s.Open(ctx, key)
	if err != nil {
		return err
	}
	return file.Close()
}

// Open возвращает отдельный дескриптор файла для каждого читателя.
func (s *FileStore) Open(ctx context.Context, key storage.FileKey) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(s.dir, key.String()))
	if errors.Is(err, os.ErrNotExist) {
		return nil, storage.ErrFileNotFound
	}
	if err != nil {
		return nil, err
	}
	return f, nil
}
