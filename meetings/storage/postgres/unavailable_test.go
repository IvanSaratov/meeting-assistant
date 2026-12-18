package postgres

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/lib/pq"
)

func TestDatabaseUnavailable(t *testing.T) {
	for _, tc := range []struct {
		err         error
		unavailable bool
	}{
		{driver.ErrBadConn, true},
		{io.EOF, true},
		{&net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}, true},
		{&net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}, true},
		{&pq.Error{Code: "08006"}, true},
		{&pq.Error{Code: "57P01"}, true},
		{&pq.Error{Code: "57P03"}, true},
		{&pq.Error{Code: "42P01"}, false},
		{&pq.Error{Code: "28P01"}, false},
		{context.Canceled, false},
		{context.DeadlineExceeded, false},
	} {
		err := databaseError("claim", fmt.Errorf("query: %w", tc.err))
		if !errors.Is(err, tc.err) || errors.Is(err, storage.ErrDatabaseUnavailable) != tc.unavailable {
			t.Errorf("%v: got %v, want unavailable=%t and original error", tc.err, err, tc.unavailable)
		}
	}
}

func TestDatabaseUnavailableWhileReadingChunks(t *testing.T) {
	db, mock := mockDatabase(t)
	rows := sqlmock.NewRows([]string{"payload"}).AddRow([]byte("a")).AddRow([]byte("b")).RowError(1, io.ErrUnexpectedEOF)
	mock.ExpectQuery("SELECT c.payload").WillReturnRows(rows).RowsWillBeClosed()
	file, err := NewFileStore(db).Open(t.Context(), storage.FileKey{1})
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if string(data) != "a" || !errors.Is(err, storage.ErrDatabaseUnavailable) || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("partial read: %q, %v", data, err)
	}
}
