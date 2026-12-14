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

func register(t *testing.T, store *MetadataStore, recording storage.RecordingRegistration) int64 {
	t.Helper()
	id, err := store.Register(context.Background(), recording)
	if err != nil || id == 0 {
		t.Fatalf("Register(%q) = %d, %v", recording.Key, id, err)
	}
	return id
}

func insertCreatedTask(t *testing.T, db *sql.DB, id int64) {
	t.Helper()
	if _, err := db.Exec("INSERT INTO processing_tasks (meeting_id, state) VALUES ($1, 'created')", id); err != nil {
		t.Fatal(err)
	}
}

func TestRecordingRegistration(t *testing.T) {
	ctx := context.Background()
	db := testDB(t)
	store := NewMetadataStore(db)
	r := storage.RecordingRegistration{
		Key: storage.FileKey{1}, Size: 1,
	}
	id := register(t, store, r)
	changed := r
	changed.SHA256[0]++
	if _, err := store.Register(ctx, changed); !errors.Is(err, storage.ErrFileConflict) {
		t.Fatalf("registering a different file with the same delivery key: got %v, want ErrFileConflict", err)
	}
	if key, err := store.FileKey(ctx, id); err != nil || key != r.Key {
		t.Fatalf("file key lookup returned %v, %v", key, err)
	}
	const missingID int64 = 0
	if _, err := store.FileKey(ctx, missingID); !errors.Is(err, storage.ErrFileNotFound) {
		t.Fatalf("file key lookup for missing meeting: got %v, want ErrFileNotFound", err)
	}
	if _, err := store.Status(ctx, missingID); !errors.Is(err, storage.ErrMeetingNotFound) {
		t.Fatalf("status lookup for missing meeting: got %v, want ErrMeetingNotFound", err)
	}
	status, err := store.Status(ctx, id)
	if err != nil || status.MeetingID != id || status.State != "uploaded" || status.CreatedAt.IsZero() || !status.StateChangedAt.Equal(status.CreatedAt) {
		t.Fatalf("new meeting status: %+v, %v", status, err)
	}
	insertCreatedTask(t, db, id)
	if status, err := store.Status(ctx, id); err != nil || status.State != "created" || status.StateChangedAt.IsZero() {
		t.Fatalf("new task status: %+v, %v", status, err)
	}
	if _, err := db.Exec("UPDATE processing_tasks SET state = 'failed', error_message = 'timeout' WHERE meeting_id = $1", id); err != nil {
		t.Fatal(err)
	}
	if again := register(t, store, r); again != id {
		t.Fatalf("repeat registration returned meeting %d, want %d", again, id)
	}
	status, err = store.Status(ctx, id)
	if err != nil || status.State != "failed" || status.ErrorMessage != "timeout" || status.StateChangedAt.Before(status.CreatedAt) {
		t.Fatalf("status after failure and repeat registration: %+v, %v", status, err)
	}
	if _, err := db.Exec("UPDATE processing_tasks SET error_message = NULL WHERE meeting_id = $1", id); err != nil {
		t.Fatal(err)
	}
	if status, err := store.Status(ctx, id); err != nil || status.ErrorMessage != "no failure reason was recorded" {
		t.Fatalf("status with no stored failure reason: %+v, %v", status, err)
	}
}

func TestConcurrentRecordingUploads(t *testing.T) {
	db := testDB(t)
	service, err := meetings.NewRecordingService(meetings.RecordingConfig{
		Files: NewFileStore(db), Metadata: NewMetadataStore(db), TempDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const key, original = "delivery-1", "recording A\x00\xff"
	type result struct {
		id  int64
		err error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for range 2 {
		go func() {
			<-start
			id, err := service.AcceptRecording(ctx, key, strings.NewReader(original))
			results <- result{id, err}
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || first.id <= 0 || first.id != second.id {
		t.Fatalf("concurrent uploads returned (%d, %v) and (%d, %v)", first.id, first.err, second.id, second.err)
	}
	if _, err := service.AcceptRecording(ctx, key, strings.NewReader("recording B\x00\xff")); !errors.Is(err, storage.ErrFileConflict) {
		t.Fatalf("changed bytes with the same key: got %v, want ErrFileConflict", err)
	}
	file, err := service.OpenRecording(ctx, first.id)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	got, err := io.ReadAll(file)
	if err != nil || string(got) != original {
		t.Fatalf("opened recording = %q, %v; want %q", got, err, original)
	}
	var originals, meetingsCount, tasks int
	err = db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM recording_originals),
		(SELECT count(*) FROM meetings), (SELECT count(*) FROM processing_tasks)`).Scan(&originals, &meetingsCount, &tasks)
	if err != nil || originals != 1 || meetingsCount != 1 || tasks != 0 {
		t.Fatalf("after uploads: %d originals, %d meetings, %d tasks; want 1, 1, 0; error: %v", originals, meetingsCount, tasks, err)
	}
}

func TestClaimSkipsLockedTask(t *testing.T) {
	db := testDB(t)
	store := NewMetadataStore(db)
	r := storage.RecordingRegistration{
		Key: storage.FileKey{1}, Size: 1,
	}
	first := register(t, store, r)
	r.Key = storage.FileKey{2}
	second := register(t, store, r)
	insertCreatedTask(t, db, first)
	insertCreatedTask(t, db, second)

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
	if status, err := store.Status(ctx, second); err != nil || status.State != "processing" {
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
