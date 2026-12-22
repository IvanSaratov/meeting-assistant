package postgres

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"io"
	"sync"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

// FileStore записывает файлы встречи по частям в одной транзакции.
type FileStore struct{ db *sql.DB }

var _ storage.FileStore = (*FileStore)(nil)

func NewFileStore(db *sql.DB) *FileStore { return &FileStore{db: db} }

func (s *FileStore) Put(ctx context.Context, key storage.FileKey, src io.ReadSeeker, size int64, digest [32]byte) error {
	if s == nil || s.db == nil {
		return errNoDatabase
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return databaseError("put_file", err)
	}
	defer tx.Rollback()
	const claim = `INSERT INTO recording_originals (original_key, sha256, size_bytes) VALUES ($1, $2, $3)
		ON CONFLICT (original_key) DO NOTHING`
	res, err := tx.ExecContext(ctx, claim, key[:], digest[:], size)
	if err != nil {
		return databaseError("put_file", err)
	}
	inserted, err := res.RowsAffected()
	if err != nil {
		return databaseError("put_file", err)
	}
	if inserted == 0 {
		// При повторной записи сверяем уже сохранённый файл.
		var matches bool
		err := tx.QueryRowContext(ctx, `SELECT sha256 = $2 AND size_bytes = $3 FROM recording_originals WHERE original_key = $1`,
			key[:], digest[:], size).Scan(&matches)
		if err != nil {
			return databaseError("put_file", err)
		}
		if !matches {
			return storage.ErrFileConflict
		}
		return databaseError("put_file", tx.Commit())
	}

	const maxChunkSize = 256 << 10
	const insert = `INSERT INTO recording_original_chunks (original_key, part, payload) VALUES ($1, $2, $3)`
	var stmt *sql.Stmt
	if size > maxChunkSize {
		stmt, err = tx.PrepareContext(ctx, insert)
		if err != nil {
			return databaseError("put_file", err)
		}
	}

	chunkSize := int(min(max(size, 1), maxChunkSize))
	input := bufio.NewReaderSize(src, chunkSize)
	hash := sha256.New()
	var written int64
	for part := int64(0); ; part++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunk, readErr := input.Peek(chunkSize)
		if readErr != nil && readErr != io.EOF {
			return readErr
		}
		if len(chunk) == 0 {
			break
		}
		if int64(len(chunk)) > size-written {
			return errors.New("file exceeds the declared size")
		}
		if stmt != nil {
			_, err = stmt.ExecContext(ctx, key[:], part, chunk)
		} else {
			_, err = tx.ExecContext(ctx, insert, key[:], part, chunk)
		}
		if err != nil {
			return databaseError("put_file", err)
		}
		hash.Write(chunk)
		written += int64(len(chunk))
		input.Discard(len(chunk))
		if readErr == io.EOF {
			break
		}
	}
	if written != size || !bytes.Equal(hash.Sum(nil), digest[:]) {
		return errors.New("file size or checksum changed")
	}
	return databaseError("put_file", tx.Commit())
}

// Check проверяет наличие файла без выборки его частей.
func (s *FileStore) Check(ctx context.Context, key storage.FileKey) error {
	if s == nil || s.db == nil {
		return errNoDatabase
	}
	const query = `SELECT EXISTS (SELECT 1 FROM recording_originals WHERE original_key = $1)`
	var exists bool
	if err := s.db.QueryRowContext(ctx, query, key[:]).Scan(&exists); err != nil {
		return databaseError("check_file", err)
	}
	if !exists {
		return storage.ErrFileNotFound
	}
	return nil
}

func (s *FileStore) Open(ctx context.Context, key storage.FileKey) (io.ReadCloser, error) {
	if s == nil || s.db == nil {
		return nil, errNoDatabase
	}
	const query = `SELECT c.payload FROM recording_originals o
		LEFT JOIN recording_original_chunks c ON c.original_key = o.original_key
		WHERE o.original_key = $1 ORDER BY c.part`
	rows, err := s.db.QueryContext(ctx, query, key[:])
	if err != nil {
		return nil, databaseError("open_file", err)
	}
	if !rows.Next() {
		err := rows.Err()
		rows.Close()
		if err != nil {
			return nil, databaseError("open_file", err)
		}
		return nil, storage.ErrFileNotFound
	}
	reader := &chunkReader{ctx: ctx, rows: rows}
	if err := rows.Scan(&reader.chunk); err != nil {
		rows.Close()
		return nil, databaseError("open_file", err)
	}
	// Пока читаем RawBytes, database/sql откладывает закрытие Rows до Next или Close.
	// При отмене освобождаем соединение, даже если клиент перестал читать.
	reader.stop = context.AfterFunc(ctx, func() { reader.closeRows() })
	return reader, nil
}

type chunkReader struct {
	ctx   context.Context
	stop  func() bool
	mu    sync.Mutex
	rows  *sql.Rows
	chunk sql.RawBytes
}

func (r *chunkReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	for len(r.chunk) == 0 {
		if !r.rows.Next() {
			if err := r.rows.Err(); err != nil {
				return 0, databaseError("read_file", err)
			}
			return 0, io.EOF
		}
		if err := r.rows.Scan(&r.chunk); err != nil {
			return 0, databaseError("read_file", err)
		}
	}
	n := copy(p, r.chunk)
	r.chunk = r.chunk[n:]
	return n, nil
}

func (r *chunkReader) Close() error {
	r.stop()
	return r.closeRows()
}

func (r *chunkReader) closeRows() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.chunk = nil
	return databaseError("close_file", r.rows.Close())
}
