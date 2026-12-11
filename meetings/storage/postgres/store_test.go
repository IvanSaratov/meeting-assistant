package postgres

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

func getUser(t *testing.T, db *sql.DB, externalID string) meetings.User {
	t.Helper()
	identity := meetings.Identity{Source: "telegram", ExternalID: externalID}
	user, err := NewUserStore(db).GetOrCreateUser(context.Background(), identity)
	if err != nil || user.ID == 0 || user.Identity != identity {
		t.Fatalf("GetOrCreateUser(%v) = %+v, %v", identity, user, err)
	}
	return user
}

func register(t *testing.T, store *MetadataStore, recording storage.RecordingRegistration) int64 {
	t.Helper()
	id, err := store.Register(context.Background(), recording)
	if err != nil || id == 0 {
		t.Fatalf("Register(%q) = %d, %v", recording.DeliveryKey, id, err)
	}
	return id
}

func TestRecordingRegistration(t *testing.T) {
	ctx := context.Background()
	db := testDB(t)
	store := NewMetadataStore(db)
	owner := getUser(t, db, "owner")
	if again := getUser(t, db, "owner"); again.ID != owner.ID || !again.CreatedAt.Equal(owner.CreatedAt) {
		t.Fatalf("repeat user registration returned %+v, want %+v", again, owner)
	}
	r := storage.RecordingRegistration{
		OwnerID: owner.ID, DeliveryKey: "upload", Key: storage.FileKey{1}, Size: 1, Format: "wav",
	}
	id := register(t, store, r)
	changed := r
	changed.SHA256[0]++
	if _, err := store.Register(ctx, changed); !errors.Is(err, storage.ErrFileConflict) {
		t.Fatalf("registering a different file with the same delivery key: got %v, want ErrFileConflict", err)
	}
	if key, err := store.FileKey(ctx, owner.ID, id); err != nil || key != r.Key {
		t.Fatalf("owner file key lookup returned %v, %v", key, err)
	}
	other := getUser(t, db, "other")
	if _, err := store.FileKey(ctx, other.ID, id); !errors.Is(err, storage.ErrFileNotFound) {
		t.Fatalf("file key lookup by another owner: got %v, want ErrFileNotFound", err)
	}
	if _, err := store.Status(ctx, other.ID, id); !errors.Is(err, storage.ErrMeetingNotFound) {
		t.Fatalf("status lookup by another owner: got %v, want ErrMeetingNotFound", err)
	}
	status, err := store.Status(ctx, owner.ID, id)
	if err != nil || status.MeetingID != id || status.State != "created" || status.StateChangedAt.IsZero() {
		t.Fatalf("new meeting status: %+v, %v", status, err)
	}
	if _, err := db.Exec("UPDATE processing_tasks SET state = 'failed', error_message = 'timeout' WHERE meeting_id = $1", id); err != nil {
		t.Fatal(err)
	}
	if again := register(t, store, r); again != id {
		t.Fatalf("repeat registration returned meeting %d, want %d", again, id)
	}
	status, err = store.Status(ctx, owner.ID, id)
	if err != nil || status.State != "failed" || status.ErrorMessage != "timeout" || status.StateChangedAt.Before(status.CreatedAt) {
		t.Fatalf("status after failure and repeat registration: %+v, %v", status, err)
	}
	if _, err := db.Exec("UPDATE processing_tasks SET error_message = NULL WHERE meeting_id = $1", id); err != nil {
		t.Fatal(err)
	}
	if status, err := store.Status(ctx, owner.ID, id); err != nil || status.ErrorMessage != "no failure reason was recorded" {
		t.Fatalf("status with no stored failure reason: %+v, %v", status, err)
	}
}

func TestRegistrationRollsBackWithTask(t *testing.T) {
	db := testDB(t)
	r := storage.RecordingRegistration{
		OwnerID: getUser(t, db, "owner").ID, DeliveryKey: "upload", Size: 1, Format: "wav",
	}
	// Ошибка при создании задачи должна откатить и создание встречи.
	if _, err := db.Exec("ALTER TABLE processing_tasks ADD CHECK (state <> 'created')"); err != nil {
		t.Fatal(err)
	}
	if _, err := NewMetadataStore(db).Register(context.Background(), r); err == nil {
		t.Fatal("expected task creation to fail")
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM meetings").Scan(&count); err != nil || count != 0 {
		t.Fatalf("got %d meetings after rollback, want 0; error: %v", count, err)
	}
}

func TestClaimSkipsLockedTask(t *testing.T) {
	db := testDB(t)
	store := NewMetadataStore(db)
	r := storage.RecordingRegistration{
		OwnerID: getUser(t, db, "owner").ID, DeliveryKey: "first", Key: storage.FileKey{1}, Size: 1, Format: "wav",
	}
	first := register(t, store, r)
	r.DeliveryKey, r.Key = "second", storage.FileKey{2}
	second := register(t, store, r)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "SELECT meeting_id FROM processing_tasks WHERE meeting_id = $1 FOR UPDATE", first); err != nil {
		t.Fatal(err)
	}
	// Первая задача заблокирована, за вторую конкурируют два воркера.
	claimed := make(chan bool, 2)
	claim := func() {
		task, ok, err := store.Claim(ctx)
		if err != nil || ok && (task.MeetingID != second || task.FileKey != r.Key) {
			t.Errorf("claim with first task locked: task=%+v, ok=%t, err=%v", task, ok, err)
		}
		claimed <- ok
	}
	go claim()
	claim()
	one, other := <-claimed, <-claimed
	if one == other {
		t.Fatalf("expected exactly one worker to claim the task, got %t and %t", one, other)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if task, ok, err := store.Claim(ctx); err != nil || !ok || task.MeetingID != first {
		t.Fatalf("claim after releasing the lock: task=%+v, ok=%t, err=%v", task, ok, err)
	}
	if task, ok, err := store.Claim(ctx); err != nil || ok {
		t.Fatalf("claim from empty queue: task=%+v, ok=%t, err=%v", task, ok, err)
	}
	if status, err := store.Status(ctx, r.OwnerID, second); err != nil || status.State != "processing" {
		t.Fatalf("claimed task status: %+v, %v", status, err)
	}
}

func TestFileStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	files := NewFileStore(testDB(t))
	key := storage.FileKey{1}
	data := bytes.Repeat([]byte("recording"), 96<<10)
	digest := sha256.Sum256(data)
	put := func(hash [sha256.Size]byte) error {
		return files.Put(ctx, key, bytes.NewReader(data), int64(len(data)), hash)
	}
	if err := put([sha256.Size]byte{}); err == nil {
		t.Fatal("expected a checksum error")
	}
	if file, err := files.Open(ctx, key); !errors.Is(err, storage.ErrFileNotFound) {
		if file != nil {
			file.Close()
		}
		t.Fatalf("opening the recording after rollback: got %v, want ErrFileNotFound", err)
	}
	if err := put(digest); err != nil {
		t.Fatal(err)
	}
	if err := put(digest); err != nil {
		t.Fatalf("writing the same recording again: %v", err)
	}
	if err := put([sha256.Size]byte{}); !errors.Is(err, storage.ErrFileConflict) {
		t.Fatalf("writing a conflicting recording: got %v, want ErrFileConflict", err)
	}
	file, err := files.Open(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	got, err := io.ReadAll(file)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("read %d bytes, want the original %d bytes, error: %v", len(got), len(data), err)
	}
}

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	raw := os.Getenv("TEST_POSTGRES_URL")
	if raw == "" {
		t.Skip("set TEST_POSTGRES_URL to run this test")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("TEST_POSTGRES_URL must be a PostgreSQL connection URL")
	}

	// Все соединения теста работают в своей схеме.
	schema := fmt.Sprintf("meetings_test_%d_%d", os.Getpid(), time.Now().UnixNano())
	params := u.Query()
	params.Set("search_path", schema)
	u.RawQuery = params.Encode()
	db, err := Open(context.Background(), u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Error(err)
		}
	})

	files, err := filepath.Glob("../../../migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatal("no SQL migrations found")
	}
	for _, file := range files {
		migration, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(migration), "-- +goose Down")
		if _, err := db.Exec(up); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}
	return db
}
