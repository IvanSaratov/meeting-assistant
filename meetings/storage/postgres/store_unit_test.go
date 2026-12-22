package postgres

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

func mockDatabase(t *testing.T) (*sql.DB, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		mock.ExpectClose()
		if err := db.Close(); err != nil {
			t.Error(err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	return db, mock
}

func TestRegister(t *testing.T) {
	db, mock := mockDatabase(t)
	store := NewMetadataStore(db)
	recording := storage.RecordingRegistration{Key: storage.FileKey{1}, SHA256: sha256.Sum256([]byte("a")), Size: 1}
	insert := func() *sqlmock.ExpectedQuery {
		return mock.ExpectQuery("INSERT INTO meetings").WithArgs(recording.Key[:], recording.SHA256[:], recording.Size)
	}
	insert().WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(42))
	if id := register(t, store, recording); id != 42 {
		t.Fatalf("got meeting %d, want 42", id)
	}
	failure := errors.New("insert failed")
	insert().WillReturnError(failure)
	if id, err := store.Register(t.Context(), recording); id != 0 || !errors.Is(err, failure) {
		t.Fatalf("failed insert returned %d, %v", id, err)
	}
}

func TestFileKey(t *testing.T) {
	db, mock := mockDatabase(t)
	store := NewMetadataStore(db)
	key := storage.FileKey{1}
	const query = "SELECT original_key"
	mock.ExpectQuery(query).WithArgs(42).WillReturnRows(sqlmock.NewRows([]string{"original_key"}).AddRow(key[:]))
	if got, err := store.FileKey(t.Context(), 42); got != key || err != nil {
		t.Fatalf("FileKey returned %v, %v", got, err)
	}
	failure := errors.New("lookup failed")
	mock.ExpectQuery(query).WithArgs(42).WillReturnError(failure)
	if _, err := store.FileKey(t.Context(), 42); !errors.Is(err, failure) {
		t.Fatalf("lookup error: %v", err)
	}
}

func taskRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "meeting_id", "operation", "attempt"})
}

func TestClaimCommit(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want worker.Task
	}{
		{nil, worker.Task{ID: 73, MeetingID: 42, Operation: worker.OperationSummarize, Attempt: 2}},
		{errors.New("commit failed"), worker.Task{}},
	} {
		db, mock := mockDatabase(t)
		mock.ExpectBegin()
		mock.ExpectQuery("UPDATE processing_tasks").
			WithArgs(meetings.StateCreated, meetings.StateProcessing).
			WillReturnRows(taskRows().AddRow(73, 42, "summarize", 2))
		mock.ExpectCommit().WillReturnError(tc.err)
		task, ok, err := NewMetadataStore(db).Claim(t.Context())
		if task != tc.want || ok != (tc.err == nil) || !errors.Is(err, tc.err) {
			t.Fatalf("commit error %v: Claim returned %+v, %t, %v", tc.err, task, ok, err)
		}
	}
}

func statusRows(extra ...string) *sqlmock.Rows {
	columns := []string{"id", "created_at", "original_key",
		"id", "attempt", "state", "state_changed_at", "error_message", "result_key",
		"id", "attempt", "state", "state_changed_at", "error_message", "result_key"}
	return sqlmock.NewRows(append(columns, extra...))
}

func TestStatusReadsBothOperations(t *testing.T) {
	db, mock := mockDatabase(t)
	original, transcript := storage.FileKey{1}, storage.FileKey{2}
	created := time.Unix(1000, 0).UTC()
	finished := created.Add(time.Minute)
	rows := statusRows().AddRow(42, created, original[:],
		73, 1, "transcribed", finished, "", transcript[:], 74, 2, "failed", nil, "timeout", nil)
	mock.ExpectQuery("SELECT").WithArgs(42).WillReturnRows(rows)
	want := storage.StatusRecord{
		MeetingID: 42, CreatedAt: created, OriginalKey: original,
		Transcription: storage.OperationRecord{TaskID: 73, Attempt: 1, State: "transcribed", StateChangedAt: finished, ResultKey: transcript},
		Summary:       storage.OperationRecord{TaskID: 74, Attempt: 2, State: "failed", ErrorMessage: "timeout"},
	}
	if got, err := NewMetadataStore(db).Status(t.Context(), 42); got != want || err != nil {
		t.Fatalf("Status returned %+v, %v; want %+v", got, err, want)
	}
}

func TestListDiscardsPartialRows(t *testing.T) {
	db, mock := mockDatabase(t)
	created := time.Unix(1000, 0).UTC()
	first, second := storage.FileKey{1}, storage.FileKey{2}
	readErr := errors.New("connection lost")
	rows := statusRows("description", "description_limit").
		AddRow(42, created, second[:], 0, 0, "", nil, "", nil, 0, 0, "", nil, "", nil, "", 0).
		AddRow(41, created, first[:], 0, 0, "", nil, "", nil, 0, 0, "", nil, "", nil, "", 0).
		RowError(1, readErr)
	mock.ExpectQuery("SELECT").WillReturnRows(rows).RowsWillBeClosed()
	if got, err := NewMetadataStore(db).List(t.Context()); !errors.Is(err, readErr) || len(got) != 0 {
		t.Fatalf("interrupted query returned %+v, %v", got, err)
	}
}
