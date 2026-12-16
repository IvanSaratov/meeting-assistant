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
	"sync"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/llm"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
)

func register(t *testing.T, store *MetadataStore, recording storage.RecordingRegistration) int64 {
	t.Helper()
	id, err := store.Register(context.Background(), recording)
	if err != nil || id == 0 {
		t.Fatalf("Register(%q) = %d, %v", recording.Key, id, err)
	}
	return id
}

func insertCreatedTask(t *testing.T, db *sql.DB, meetingID int64, operation string) int64 {
	t.Helper()
	const insert = `INSERT INTO processing_tasks (meeting_id, operation, state)
		VALUES ($1, $2, 'created') RETURNING id`
	var id int64
	if err := db.QueryRow(insert, meetingID, operation).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func recordingService(t *testing.T, db *sql.DB) *meetings.RecordingService {
	t.Helper()
	return processingService(t, NewMetadataStore(db), nil, nil)
}

func processingService(t *testing.T, store *MetadataStore, recognizer speech.Client, summarizer llm.Client) *meetings.RecordingService {
	t.Helper()
	cfg := meetings.RecordingConfig{
		Files: NewFileStore(store.db), Metadata: store, TempDir: t.TempDir(),
		Speech: recognizer, LLM: summarizer,
	}
	if recognizer != nil || summarizer != nil {
		cfg.Queue = store
	}
	service, err := meetings.NewRecordingService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return service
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
	service := recordingService(t, db)
	status, err := service.Status(ctx, id)
	if err != nil || status.MeetingID != id || status.State != "uploaded" || status.CreatedAt.IsZero() || !status.StateChangedAt.Equal(status.CreatedAt) {
		t.Fatalf("new meeting status: %+v, %v", status, err)
	}
	taskID := insertCreatedTask(t, db, id, "transcribe")
	if status, err := service.Status(ctx, id); err != nil || status.State != "created" || status.StateChangedAt.IsZero() {
		t.Fatalf("new task status: %+v, %v", status, err)
	}
	if _, err := db.Exec("UPDATE processing_tasks SET state = 'failed', error_message = 'timeout' WHERE id = $1", taskID); err != nil {
		t.Fatal(err)
	}
	if again := register(t, store, r); again != id {
		t.Fatalf("repeat registration returned meeting %d, want %d", again, id)
	}
	status, err = service.Status(ctx, id)
	if err != nil || status.State != "failed" || status.ErrorMessage != "timeout" || status.StateChangedAt.Before(status.CreatedAt) {
		t.Fatalf("status after failure and repeat registration: %+v, %v", status, err)
	}
	if _, err := db.Exec("UPDATE processing_tasks SET error_message = NULL WHERE id = $1", taskID); err != nil {
		t.Fatal(err)
	}
	if status, err := service.Status(ctx, id); err != nil || status.ErrorMessage != "no failure reason was recorded" {
		t.Fatalf("status with no stored failure reason: %+v, %v", status, err)
	}
}

func TestMeetingStatusWithBothOperations(t *testing.T) {
	db := testDB(t)
	service := recordingService(t, db)
	id := register(t, NewMetadataStore(db), storage.RecordingRegistration{Key: storage.FileKey{1}, Size: 1})
	transcriptKey, summaryKey := storage.FileKey{2}, storage.FileKey{3}
	_, err := db.Exec(`INSERT INTO processing_tasks (meeting_id, operation, state, error_message, result_key)
		VALUES ($1, 'transcribe', 'transcribed', NULL, $2), ($1, 'summarize', 'failed', 'timeout', NULL)`, id, transcriptKey[:])
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	status, err := service.Status(ctx, id)
	if err != nil || status.State != meetings.StateFailed || status.ErrorMessage != "timeout" ||
		status.Transcription.State != meetings.StateTranscribed || status.Transcription.ErrorMessage != "" ||
		status.Summary.State != meetings.StateFailed || status.Summary.ErrorMessage != "timeout" {
		t.Fatalf("status after summary failure: %+v, %v", status, err)
	}
	transcription := status.Transcription
	_, err = db.Exec(`UPDATE processing_tasks SET state = 'summarized', error_message = NULL, result_key = $2
		WHERE meeting_id = $1 AND operation = 'summarize'`, id, summaryKey[:])
	if err != nil {
		t.Fatal(err)
	}
	status, err = service.Status(ctx, id)
	if err != nil || status.State != meetings.StateCompleted || status.ErrorMessage != "" ||
		status.Transcription != transcription || status.Summary.State != meetings.StateSummarized ||
		status.Summary.ErrorMessage != "" || !status.StateChangedAt.Equal(status.Summary.StateChangedAt) {
		t.Fatalf("status after summary success: %+v, %v", status, err)
	}
}

func concurrentResult[T comparable](t *testing.T, call func() (T, error)) T {
	t.Helper()
	var results [2]T
	var errs [2]error
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range results {
		wg.Go(func() {
			<-start
			results[i], errs[i] = call()
		})
	}
	close(start)
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || results[0] != results[1] {
		t.Fatalf("concurrent calls returned (%v, %v) and (%v, %v)", results[0], errs[0], results[1], errs[1])
	}
	return results[0]
}

func TestConcurrentRecordingUploads(t *testing.T) {
	db := testDB(t)
	service := recordingService(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const key, original = "delivery-1", "recording A\x00\xff"
	id := concurrentResult(t, func() (int64, error) {
		return service.AcceptRecording(ctx, key, strings.NewReader(original))
	})
	if id <= 0 {
		t.Fatalf("invalid meeting ID %d", id)
	}
	if _, err := service.AcceptRecording(ctx, key, strings.NewReader("recording B\x00\xff")); !errors.Is(err, storage.ErrFileConflict) {
		t.Fatalf("changed bytes with the same key: got %v, want ErrFileConflict", err)
	}
	file, err := service.OpenRecording(ctx, id)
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

func TestOneTaskPerMeetingOperation(t *testing.T) {
	db := testDB(t)
	id := register(t, NewMetadataStore(db), storage.RecordingRegistration{Key: storage.FileKey{1}, Size: 1})
	transcribe := insertCreatedTask(t, db, id, "transcribe")
	summarize := insertCreatedTask(t, db, id, "summarize")
	if transcribe == summarize {
		t.Fatalf("both operations have the same task ID %d", transcribe)
	}

	for _, tc := range []struct {
		operation string
		want      pqerror.Code
	}{
		{"transcribe", pqerror.UniqueViolation},
		{"unknown", pqerror.CheckViolation},
	} {
		_, err := db.Exec(`INSERT INTO processing_tasks (meeting_id, operation, state)
			VALUES ($1, $2, 'failed')`, id, tc.operation)
		var pgErr *pq.Error
		if !errors.As(err, &pgErr) || pgErr.Code != tc.want {
			t.Errorf("inserting %q: got %v, want SQLSTATE %s", tc.operation, err, tc.want)
		}
	}
}

func TestTaskRejectsInvalidStateOrResult(t *testing.T) {
	db := testDB(t)
	id := register(t, NewMetadataStore(db), storage.RecordingRegistration{Key: storage.FileKey{1}, Size: 1})
	insertCreatedTask(t, db, id, "transcribe")
	insertCreatedTask(t, db, id, "summarize")
	key := storage.FileKey{2}
	for _, tc := range []struct {
		operation, state string
		result           []byte
	}{
		{"transcribe", "", nil},
		{"transcribe", "completed", nil},
		{"transcribe", "summarized", key[:]},
		{"summarize", "transcribed", key[:]},
		{"transcribe", "transcribed", nil},
		{"summarize", "summarized", nil},
		{"transcribe", "transcribed", key[:1]},
		{"transcribe", "failed", key[:]},
		{"summarize", "processing", key[:]},
		{"transcribe", "created", key[:]},
	} {
		_, err := db.Exec(`UPDATE processing_tasks SET state = $3, result_key = $4
			WHERE meeting_id = $1 AND operation = $2`, id, tc.operation, tc.state, tc.result)
		var pgErr *pq.Error
		if !errors.As(err, &pgErr) || pgErr.Code != pqerror.CheckViolation {
			t.Errorf("%s task with state %q: got %v, want check violation", tc.operation, tc.state, err)
		}
	}
}

func TestClaimOnlyChangesSelectedTask(t *testing.T) {
	ctx := context.Background()
	db := testDB(t)
	store := NewMetadataStore(db)
	id := register(t, store, storage.RecordingRegistration{Key: storage.FileKey{1}, Size: 1})
	first := insertCreatedTask(t, db, id, "transcribe")
	second := insertCreatedTask(t, db, id, "summarize")

	task, ok, err := store.Claim(ctx)
	want := worker.Task{ID: first, MeetingID: id, Operation: worker.OperationTranscribe, Attempt: 1}
	if err != nil || !ok || task != want {
		t.Fatalf("Claim returned %+v, %t, %v; want %+v", task, ok, err, want)
	}
	for taskID, want := range map[int64]string{first: "processing", second: "created"} {
		var state string
		err := db.QueryRow("SELECT state FROM processing_tasks WHERE id = $1", taskID).Scan(&state)
		if err != nil || state != want {
			t.Fatalf("task %d: got %q, %v; want %q", taskID, state, err, want)
		}
	}
	status, err := store.Status(ctx, id)
	if err != nil || status.Transcription.State != "processing" || status.Summary.State != "created" {
		t.Fatalf("status after first claim: %+v, %v", status, err)
	}
	task, ok, err = store.Claim(ctx)
	want = worker.Task{ID: second, MeetingID: id, Operation: worker.OperationSummarize, Attempt: 1}
	if err != nil || !ok || task != want {
		t.Fatalf("second claim returned %+v, %t, %v; want %+v", task, ok, err, want)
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
	firstTask := insertCreatedTask(t, db, first, "transcribe")
	secondTask := insertCreatedTask(t, db, second, "transcribe")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "SELECT id FROM processing_tasks WHERE id = $1 FOR UPDATE", firstTask); err != nil {
		t.Fatal(err)
	}
	// Первая задача заблокирована, за вторую конкурируют два воркера.
	claimed := make(chan bool, 2)
	claim := func() {
		task, ok, err := store.Claim(ctx)
		want := worker.Task{ID: secondTask, MeetingID: second, Operation: worker.OperationTranscribe, Attempt: 1}
		if err != nil || ok && task != want {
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
	want := worker.Task{ID: firstTask, MeetingID: first, Operation: worker.OperationTranscribe, Attempt: 1}
	if task, ok, err := store.Claim(ctx); err != nil || !ok || task != want {
		t.Fatalf("claim after releasing the lock: task=%+v, ok=%t, err=%v", task, ok, err)
	}
	if task, ok, err := store.Claim(ctx); err != nil || ok {
		t.Fatalf("claim from empty queue: task=%+v, ok=%t, err=%v", task, ok, err)
	}
	if status, err := store.Status(ctx, second); err != nil || status.Transcription.State != "processing" {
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
	db, err := Open(context.Background(), Config{DSN: u.String()})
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
