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
	key := storage.FileKey{7}
	mock.ExpectBegin()
	mock.ExpectQuery(`WHERE t\.id = candidate\.id`).
		WithArgs(meetings.StateCreated, meetings.StateProcessing).
		WillReturnRows(sqlmock.NewRows([]string{"meeting_id", "original_key"}).AddRow(42, key[:]))
	mock.ExpectCommit()

	task, ok, err := NewMetadataStore(db).Claim(context.Background())
	if err != nil || !ok || task.MeetingID != 42 || task.FileKey != key {
		t.Fatalf("Claim returned %+v, %t, %v", task, ok, err)
	}
}

func TestStatusOfMeetingWithoutTask(t *testing.T) {
	db, mock := mockDatabase(t)
	const meetingID int64 = 42
	uploadedAt := time.Unix(1000, 0).UTC()
	mock.ExpectQuery(`LEFT JOIN processing_tasks AS t ON t.meeting_id = m.id WHERE m.id = \$1`).WithArgs(meetingID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "state", "created_at", "state_changed_at", "error_message"}).
			AddRow(meetingID, nil, uploadedAt, nil, nil))

	got, err := NewMetadataStore(db).Status(context.Background(), meetingID)
	want := storage.StatusRecord{MeetingID: meetingID, State: "uploaded", CreatedAt: uploadedAt, StateChangedAt: uploadedAt}
	if err != nil || got != want {
		t.Fatalf("Status returned %+v, %v; want %+v", got, err, want)
	}
}

func TestStatusReadsFailureWithoutRecordedTransitionTime(t *testing.T) {
	db, mock := mockDatabase(t)
	const meetingID int64 = 42
	want := storage.StatusRecord{MeetingID: meetingID, CreatedAt: time.Now().UTC(),
		State: string(meetings.StateFailed), ErrorMessage: "timeout"}
	mock.ExpectQuery(`WHERE m.id = \$1`).WithArgs(meetingID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "state", "created_at", "state_changed_at", "error_message"}).
			AddRow(meetingID, want.State, want.CreatedAt, nil, want.ErrorMessage))
	got, err := NewMetadataStore(db).Status(context.Background(), meetingID)
	if err != nil || got != want {
		t.Fatalf("Status returned %+v, %v; want %+v", got, err, want)
	}
}
