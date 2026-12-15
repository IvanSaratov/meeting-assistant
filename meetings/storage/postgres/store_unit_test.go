package postgres

import (
	"context"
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

func TestRegisterNewMeeting(t *testing.T) {
	const id int64 = 42
	r := storage.RecordingRegistration{Key: storage.FileKey{1}, SHA256: sha256.Sum256([]byte("a")), Size: 1}
	for _, tc := range []struct {
		name   string
		err    error
		wantID int64
	}{
		{"inserted", nil, id},
		{"insert failed", errors.New("insert failed"), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := mockDatabase(t)
			insert := mock.ExpectQuery(`^INSERT INTO meetings`).WithArgs(r.Key[:], r.SHA256[:], r.Size)
			if tc.err != nil {
				insert.WillReturnError(tc.err)
			} else {
				insert.WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
			}

			got, err := NewMetadataStore(db).Register(context.Background(), r)
			if got != tc.wantID || !errors.Is(err, tc.err) {
				t.Fatalf("Register returned %d, %v; want %d, %v", got, err, tc.wantID, tc.err)
			}
		})
	}
}

func TestRegisterRepeatedDelivery(t *testing.T) {
	const existingID int64 = 42
	r := storage.RecordingRegistration{Key: storage.FileKey{1}, SHA256: sha256.Sum256([]byte("a")), Size: 1}
	for _, tc := range []struct {
		name    string
		matches bool
		wantID  int64
		wantErr error
	}{
		{"same recording", true, existingID, nil},
		{"different recording", false, 0, storage.ErrFileConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := mockDatabase(t)
			mock.ExpectQuery(`ON CONFLICT \(original_key\) DO NOTHING RETURNING id$`).WithArgs(r.Key[:], r.SHA256[:], r.Size).
				WillReturnRows(sqlmock.NewRows([]string{"id"}))
			mock.ExpectQuery(`^SELECT id, sha256 = \$2 AND size_bytes = \$3 FROM meetings WHERE original_key = \$1$`).
				WithArgs(r.Key[:], r.SHA256[:], r.Size).
				WillReturnRows(sqlmock.NewRows([]string{"id", "matches"}).AddRow(existingID, tc.matches))
			got, err := NewMetadataStore(db).Register(context.Background(), r)
			if got != tc.wantID || !errors.Is(err, tc.wantErr) {
				t.Fatalf("Register returned %d, %v; want %d, %v", got, err, tc.wantID, tc.wantErr)
			}
		})
	}
}

func TestFileKeyLooksUpMeetingByID(t *testing.T) {
	const meetingID int64 = 42
	const query = `^SELECT original_key FROM meetings WHERE id = \$1$`
	key := storage.FileKey{1}
	dbErr := errors.New("database query failed")
	for _, tc := range []struct {
		name    string
		rows    *sqlmock.Rows
		wantKey storage.FileKey
		wantErr error
	}{
		{name: "found", rows: sqlmock.NewRows([]string{"original_key"}).AddRow(key[:]), wantKey: key},
		{name: "missing", rows: sqlmock.NewRows([]string{"original_key"}), wantErr: storage.ErrFileNotFound},
		{name: "query failed", wantErr: dbErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := mockDatabase(t)
			expectation := mock.ExpectQuery(query).WithArgs(meetingID)
			if tc.rows == nil {
				expectation.WillReturnError(dbErr)
			} else {
				expectation.WillReturnRows(tc.rows)
			}

			got, err := NewMetadataStore(db).FileKey(context.Background(), meetingID)
			if got != tc.wantKey || !errors.Is(err, tc.wantErr) {
				t.Fatalf("FileKey returned %v, %v; want %v, %v", got, err, tc.wantKey, tc.wantErr)
			}
		})
	}
}

func TestClaimUpdatesByTaskID(t *testing.T) {
	db, mock := mockDatabase(t)
	mock.ExpectBegin()
	mock.ExpectQuery(`WHERE t\.id = candidate\.id`).
		WithArgs(meetings.StateCreated, meetings.StateProcessing).
		WillReturnRows(sqlmock.NewRows([]string{"id", "meeting_id", "operation", "attempt"}).AddRow(73, 42, "summarize", 2))
	mock.ExpectCommit()

	task, ok, err := NewMetadataStore(db).Claim(context.Background())
	want := worker.Task{ID: 73, MeetingID: 42, Operation: worker.OperationSummarize, Attempt: 2}
	if err != nil || !ok || task != want {
		t.Fatalf("Claim returned %+v, %t, %v; want %+v", task, ok, err, want)
	}
}

func TestClaimDoesNotReturnUncommittedTask(t *testing.T) {
	db, mock := mockDatabase(t)
	commitErr := errors.New("commit failed")
	mock.ExpectBegin()
	mock.ExpectQuery(`UPDATE processing_tasks`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "meeting_id", "operation", "attempt"}).AddRow(73, 42, "transcribe", 1))
	mock.ExpectCommit().WillReturnError(commitErr)

	task, ok, err := NewMetadataStore(db).Claim(context.Background())
	if task != (worker.Task{}) || ok || !errors.Is(err, commitErr) {
		t.Fatalf("Claim returned %+v, %t, %v; want no task and %v", task, ok, err, commitErr)
	}
}

func statusRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "created_at", "original_key",
		"id", "attempt", "state", "state_changed_at", "error_message", "result_key",
		"id", "attempt", "state", "state_changed_at", "error_message", "result_key"})
}

func TestStatusReadsBothOperations(t *testing.T) {
	const meetingID int64 = 42
	original, transcript, summary := storage.FileKey{1}, storage.FileKey{2}, storage.FileKey{3}
	created := time.Unix(1000, 0).UTC()
	first, second := created.Add(time.Minute), created.Add(2*time.Minute)
	for _, tc := range []struct {
		name    string
		rows    *sqlmock.Rows
		want    storage.StatusRecord
		wantErr error
	}{
		{
			name: "without tasks",
			rows: statusRows().AddRow(meetingID, created, original[:], 0, 0, "", nil, "", nil, 0, 0, "", nil, "", nil),
			want: storage.StatusRecord{MeetingID: meetingID, CreatedAt: created, OriginalKey: original},
		},
		{
			name: "unknown transition time",
			rows: statusRows().AddRow(meetingID, created, original[:], 73, 0, "failed", nil, "timeout", nil, 0, 0, "", nil, "", nil),
			want: storage.StatusRecord{MeetingID: meetingID, CreatedAt: created, OriginalKey: original,
				Transcription: storage.OperationRecord{TaskID: 73, State: "failed", ErrorMessage: "timeout"}},
		},
		{
			name: "summary failed",
			rows: statusRows().AddRow(meetingID, created, original[:],
				73, 1, "transcribed", first, "", transcript[:], 74, 2, "failed", second, "timeout", nil),
			want: storage.StatusRecord{MeetingID: meetingID, CreatedAt: created, OriginalKey: original,
				Transcription: storage.OperationRecord{TaskID: 73, Attempt: 1, State: "transcribed", StateChangedAt: first, ResultKey: transcript},
				Summary:       storage.OperationRecord{TaskID: 74, Attempt: 2, State: "failed", StateChangedAt: second, ErrorMessage: "timeout"}},
		},
		{
			name: "both ready",
			rows: statusRows().AddRow(meetingID, created, original[:],
				73, 1, "transcribed", first, "", transcript[:], 74, 3, "summarized", second, "", summary[:]),
			want: storage.StatusRecord{MeetingID: meetingID, CreatedAt: created, OriginalKey: original,
				Transcription: storage.OperationRecord{TaskID: 73, Attempt: 1, State: "transcribed", StateChangedAt: first, ResultKey: transcript},
				Summary:       storage.OperationRecord{TaskID: 74, Attempt: 3, State: "summarized", StateChangedAt: second, ResultKey: summary}},
		},
		{name: "missing meeting", rows: statusRows(), wantErr: storage.ErrMeetingNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := mockDatabase(t)
			mock.ExpectQuery(`WHERE m.id = \$1`).WithArgs(meetingID).WillReturnRows(tc.rows)
			got, err := NewMetadataStore(db).Status(context.Background(), meetingID)
			if got != tc.want || !errors.Is(err, tc.wantErr) {
				t.Fatalf("Status returned %+v, %v; want %+v, %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestListReadsMeetingStatuses(t *testing.T) {
	db, mock := mockDatabase(t)
	store := NewMetadataStore(db)
	created := time.Unix(1000, 0).UTC()
	first, second, result := storage.FileKey{1}, storage.FileKey{2}, storage.FileKey{3}
	rows := statusRows().
		AddRow(42, created, second[:], 73, 1, "transcribed", created, "", result[:], 0, 0, "", nil, "", nil).
		AddRow(41, created, first[:], 0, 0, "", nil, "", nil, 0, 0, "", nil, "", nil)
	const order = `ORDER BY m\.created_at DESC, m\.id DESC$`
	mock.ExpectQuery(order).WillReturnRows(rows).RowsWillBeClosed()
	got, err := store.List(context.Background())
	if err != nil || len(got) != 2 || got[0].MeetingID != 42 || got[0].Transcription.ResultKey != result ||
		got[1] != (storage.StatusRecord{MeetingID: 41, CreatedAt: created, OriginalKey: first}) {
		t.Fatalf("List returned %+v, %v", got, err)
	}

	readErr := errors.New("connection lost")
	rows = statusRows().
		AddRow(42, created, second[:], 0, 0, "", nil, "", nil, 0, 0, "", nil, "", nil).
		AddRow(41, created, first[:], 0, 0, "", nil, "", nil, 0, 0, "", nil, "", nil).
		RowError(1, readErr)
	mock.ExpectQuery(order).WillReturnRows(rows).RowsWillBeClosed()
	if got, err := store.List(context.Background()); !errors.Is(err, readErr) || len(got) != 0 {
		t.Fatalf("interrupted query: got %+v, %v; want no partial list and %v", got, err, readErr)
	}
}
