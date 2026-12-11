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

func TestGetOrCreateUserReadsExistingProfile(t *testing.T) {
	db, mock := mockDatabase(t)
	identity := meetings.Identity{Source: "cli", ExternalID: "owner"}
	created := time.Now().UTC()
	columns := []string{"id", "source", "external_id", "created_at"}
	mock.ExpectQuery("INSERT INTO users").WithArgs(identity.Source, identity.ExternalID).
		WillReturnRows(sqlmock.NewRows(columns))
	mock.ExpectQuery("SELECT id, source, external_id, created_at FROM users").WithArgs(identity.Source, identity.ExternalID).
		WillReturnRows(sqlmock.NewRows(columns).AddRow(7, identity.Source, identity.ExternalID, created))

	user, err := NewUserStore(db).GetOrCreateUser(context.Background(), identity)
	if err != nil || user.ID != 7 || user.Identity != identity || !user.CreatedAt.Equal(created) {
		t.Fatalf("GetOrCreateUser returned %+v, %v", user, err)
	}
}

func TestRegisterReturnsIDOnlyAfterCommit(t *testing.T) {
	const id int64 = 42
	r := storage.RecordingRegistration{OwnerID: 7, DeliveryKey: "upload", Key: storage.FileKey{1}, SHA256: sha256.Sum256([]byte("a")), Size: 1}
	delivery := sha256.Sum256([]byte(r.DeliveryKey))
	for _, tc := range []struct {
		name   string
		err    error
		wantID int64
	}{
		{"committed", nil, id},
		{"commit failed", errors.New("commit failed"), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := mockDatabase(t)
			mock.ExpectBegin()
			mock.ExpectQuery("INSERT INTO meetings").WithArgs(r.OwnerID, delivery[:], r.Key[:], r.SHA256[:], r.Size).
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
			mock.ExpectExec("INSERT INTO processing_tasks").WithArgs(id, meetings.StateCreated).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit().WillReturnError(tc.err)

			got, err := NewMetadataStore(db).Register(context.Background(), r)
			if got != tc.wantID || !errors.Is(err, tc.err) {
				t.Fatalf("Register returned %d, %v; want %d, %v", got, err, tc.wantID, tc.err)
			}
		})
	}
}

func TestFileKeyLooksUpMeetingForOwner(t *testing.T) {
	db, mock := mockDatabase(t)
	const meetingID, ownerID int64 = 42, 7
	key := storage.FileKey{1}
	mock.ExpectQuery(`SELECT original_key FROM meetings WHERE id = \$1 AND owner_id = \$2`).
		WithArgs(meetingID, ownerID).WillReturnRows(sqlmock.NewRows([]string{"original_key"}).AddRow(key[:]))
	got, err := NewMetadataStore(db).FileKey(context.Background(), ownerID, meetingID)
	if err != nil || got != key {
		t.Fatalf("FileKey returned %v, %v; want %v", got, err, key)
	}
}

func TestStatusReadsFailureWithoutRecordedTransitionTime(t *testing.T) {
	db, mock := mockDatabase(t)
	const meetingID, ownerID int64 = 42, 7
	want := storage.StatusRecord{MeetingID: meetingID, CreatedAt: time.Now().UTC(),
		State: string(meetings.StateFailed), ErrorMessage: "timeout"}
	mock.ExpectQuery(`WHERE m.id = \$1 AND m.owner_id = \$2`).WithArgs(meetingID, ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "state", "created_at", "state_changed_at", "error_message"}).
			AddRow(meetingID, want.State, want.CreatedAt, nil, want.ErrorMessage))
	got, err := NewMetadataStore(db).Status(context.Background(), ownerID, meetingID)
	if err != nil || got != want {
		t.Fatalf("Status returned %+v, %v; want %+v", got, err, want)
	}
}
