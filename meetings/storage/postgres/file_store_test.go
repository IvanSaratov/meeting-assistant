package postgres

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

func TestFileStorePutPublishesChunksAtomically(t *testing.T) {
	const firstPartSize = 256 << 10
	key := storage.FileKey{1}
	payload := append(bytes.Repeat([]byte{'a'}, firstPartSize), 'b')
	digest := sha256.Sum256(payload)
	writeErr := errors.New("write failed")
	for _, tt := range []struct {
		name string
		err  error
	}{
		{name: "commit"},
		{name: "roll back after second chunk fails", err: writeErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db, mock := mockDatabase(t)
			mock.ExpectBegin()
			mock.ExpectExec(`INSERT INTO recording_originals `).
				WithArgs(key[:], digest[:], len(payload)).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec(`INSERT INTO recording_original_chunks`).
				WithArgs(key[:], 0, payload[:firstPartSize]).WillReturnResult(sqlmock.NewResult(0, 1))
			second := mock.ExpectExec(`INSERT INTO recording_original_chunks`).
				WithArgs(key[:], 1, payload[firstPartSize:])
			if tt.err != nil {
				second.WillReturnError(tt.err)
				mock.ExpectRollback()
			} else {
				second.WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			}

			err := NewFileStore(db).Put(context.Background(), key, bytes.NewReader(payload), int64(len(payload)), digest)
			if !errors.Is(err, tt.err) {
				t.Fatalf("Put: got %v, want %v", err, tt.err)
			}
		})
	}
}

func TestFileStoreCheck(t *testing.T) {
	db, mock := mockDatabase(t)
	store := NewFileStore(db)
	key := storage.FileKey{1}
	for _, exists := range []bool{false, true} {
		mock.ExpectQuery("SELECT EXISTS").WithArgs(key[:]).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(exists))
		err := store.Check(context.Background(), key)
		if exists && err != nil || !exists && !errors.Is(err, storage.ErrFileNotFound) {
			t.Fatalf("Check with exists=%t returned %v", exists, err)
		}
	}
}

func TestFileStoreOpenStreamsChunks(t *testing.T) {
	for _, tt := range []struct {
		name       string
		closeEarly bool
	}{
		{name: "read to EOF"},
		{name: "close before EOF", closeEarly: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db, mock := mockDatabase(t)
			key := storage.FileKey{1}
			rows := sqlmock.NewRows([]string{"payload"}).AddRow([]byte("abc")).AddRow([]byte("def"))
			mock.ExpectQuery(`SELECT c\.payload FROM recording_originals`).
				WithArgs(key[:]).WillReturnRows(rows).RowsWillBeClosed()

			original, err := NewFileStore(db).Open(context.Background(), key)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := original.Close(); err != nil {
					t.Errorf("Close: %v", err)
				}
			}()
			var buf [2]byte
			for _, want := range []string{"ab", "cd"} {
				if _, err := io.ReadFull(original, buf[:]); err != nil || string(buf[:]) != want {
					t.Fatalf("ReadFull: got %q, %v, want %q", buf, err, want)
				}
			}
			if tt.closeEarly {
				return
			}
			if rest, err := io.ReadAll(original); err != nil || string(rest) != "ef" {
				t.Fatalf("ReadAll: got %q, %v, want ef", rest, err)
			}
		})
	}
}

func TestFileStoreOpenMissingOriginal(t *testing.T) {
	db, mock := mockDatabase(t)
	key := storage.FileKey{1}
	mock.ExpectQuery(`SELECT c\.payload FROM recording_originals`).WithArgs(key[:]).
		WillReturnRows(sqlmock.NewRows([]string{"payload"})).RowsWillBeClosed()

	original, err := NewFileStore(db).Open(context.Background(), key)
	if original != nil || !errors.Is(err, storage.ErrFileNotFound) {
		t.Fatalf("Open: got %v, %v, want nil, ErrFileNotFound", original, err)
	}
}
