package postgres

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/lib/pq"
)

// MEETINGS_POSTGRES_TEST_DSN указывает на тестовую PostgreSQL с применёнными миграциями.
func recordingDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("MEETINGS_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("для интеграционной проверки задайте MEETINGS_POSTGRES_TEST_DSN")
	}
	db, err := Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func testOriginalKey(t *testing.T) (key storage.OriginalKey) {
	t.Helper()
	if _, err := rand.Read(key[:]); err != nil {
		t.Fatal(err)
	}
	return key
}

type incompleteOriginal struct{ *bytes.Reader }

func (r incompleteOriginal) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 && r.Len() == 0 {
		return n, io.ErrUnexpectedEOF
	}
	return n, err
}

func TestPostgresOriginalPublication(t *testing.T) {
	// Идемпотентность сохраняется и при другой изоляции по умолчанию в базе.
	t.Setenv("PGOPTIONS", strings.TrimSpace(os.Getenv("PGOPTIONS")+" -c default_transaction_isolation=serializable"))
	db := recordingDB(t)
	store := NewOriginalStore(db)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	key := testOriginalKey(t)
	partialKey := testOriginalKey(t)
	defer db.Exec("DELETE FROM recording_originals WHERE original_key IN ($1, $2)", key[:], partialKey[:])

	// Несколько порций с разными байтами на границах проверяют их порядок при чтении.
	body := bytes.Repeat([]byte("original/"), 100000)
	body = append(body, 0, 255)
	changed := bytes.Repeat([]byte("replaced/"), 100000)
	changed = append(changed, 1, 254)
	digest := sha256.Sum256(body)
	if _, err := store.Open(ctx, key); !errors.Is(err, storage.ErrOriginalNotFound) {
		t.Fatalf("несуществующий оригинал: %v", err)
	}
	if err := store.Put(ctx, partialKey, bytes.NewReader(body[:len(body)-1]), int64(len(body)), digest); err == nil {
		t.Fatal("принята усечённая запись")
	}
	if err := store.Put(ctx, partialKey, incompleteOriginal{bytes.NewReader(body)}, int64(len(body)), digest); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("потеряна ошибка источника, переданная с последними байтами: %v", err)
	}
	if err := store.Put(ctx, partialKey, bytes.NewReader(changed), int64(len(changed)), digest); err == nil {
		t.Fatal("принята запись с неверной контрольной суммой")
	}
	if _, err := store.Open(ctx, partialKey); !errors.Is(err, storage.ErrOriginalNotFound) {
		t.Fatalf("после обрыва виден частичный оригинал: %v", err)
	}
	type result struct {
		data []byte
		err  error
	}
	results := make(chan result, 8)
	start := make(chan struct{})
	for i := 0; i < cap(results); i++ {
		data := body
		if i%2 == 1 {
			data = changed
		}
		go func(data []byte) {
			<-start
			err := store.Put(ctx, key, bytes.NewReader(data), int64(len(data)), sha256.Sum256(data))
			results <- result{data, err}
		}(data)
	}
	close(start)
	var accepted []byte
	success, conflicts := 0, 0
	for i := 0; i < cap(results); i++ {
		r := <-results
		switch {
		case r.err == nil:
			if accepted != nil && !bytes.Equal(accepted, r.data) {
				t.Fatal("опубликованы разные байты по одному ключу")
			}
			accepted = r.data
			success++
		case errors.Is(r.err, storage.ErrOriginalConflict):
			conflicts++
		default:
			t.Fatal(r.err)
		}
	}
	if success != 4 || conflicts != 4 {
		t.Fatalf("успешных %d, конфликтов %d", success, conflicts)
	}
	reader, err := NewOriginalStore(recordingDB(t)).Open(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	got, err := io.ReadAll(reader)
	if err != nil || !bytes.Equal(got, accepted) {
		t.Fatalf("изменились байты оригинала (%d), ошибка %v", len(got), err)
	}
}

func TestPostgresRecordingRegistration(t *testing.T) {
	// Идемпотентность сохраняется и при другой изоляции по умолчанию в базе.
	t.Setenv("PGOPTIONS", strings.TrimSpace(os.Getenv("PGOPTIONS")+" -c default_transaction_isolation=serializable"))
	db := recordingDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	key := testOriginalKey(t)
	user, err := NewUserStore(db).GetOrCreateUser(ctx, meetings.Identity{Source: "pg-intake-test", ExternalID: key.String()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DELETE FROM users WHERE id=$1", user.ID)
	defer db.Exec("DELETE FROM meetings WHERE owner_id=$1", user.ID)
	defer db.Exec("DELETE FROM processing_tasks WHERE meeting_id IN (SELECT id FROM meetings WHERE owner_id=$1)", user.ID)
	reg := NewRecordingRegistry(db)
	req := meetings.RecordingRegistration{
		Namespace: "pg-test", OwnerID: user.ID, DeliveryKey: strings.Repeat(key.String(), 200),
		Key: key, SHA256: sha256.Sum256([]byte("test")), Size: 4, Format: "wav",
	}

	// Ошибка вставки задачи действует только в отдельном соединении этого теста.
	broken := recordingDB(t)
	broken.SetMaxOpenConns(1)
	if _, err := broken.ExecContext(ctx, `CREATE TEMP TABLE processing_tasks (LIKE processing_tasks INCLUDING ALL, CHECK (false))`); err != nil {
		t.Fatal(err)
	}
	var constraintErr *pq.Error
	if id, err := NewRecordingRegistry(broken).Register(ctx, req); id != 0 || !errors.As(err, &constraintErr) || constraintErr.Code != "23514" {
		t.Fatalf("ожидался отказ CHECK при вставке задачи, получили %d, %v", id, err)
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM meetings WHERE owner_id=$1", user.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("откат оставил встреч: %d, ошибка %v", count, err)
	}

	type result struct {
		id  int64
		err error
	}
	results := make(chan result, 10)
	start := make(chan struct{})
	for i := 0; i < cap(results); i++ {
		go func() {
			<-start
			id, err := reg.Register(ctx, req)
			results <- result{id, err}
		}()
	}
	close(start)
	var meetingID int64
	for i := 0; i < cap(results); i++ {
		result := <-results
		if result.err != nil || result.id <= 0 || (meetingID != 0 && result.id != meetingID) {
			t.Fatalf("повторная доставка: %d, %v", result.id, result.err)
		}
		meetingID = result.id
	}
	var state string
	if err := db.QueryRowContext(ctx, "SELECT state FROM processing_tasks WHERE meeting_id=$1", meetingID).Scan(&state); err != nil || state != "created" {
		t.Fatalf("новая задача: %q, %v", state, err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE processing_tasks SET state='processing' WHERE meeting_id=$1", meetingID); err != nil {
		t.Fatal(err)
	}
	reg = NewRecordingRegistry(recordingDB(t))
	if id, err := reg.Register(ctx, req); id != meetingID || err != nil {
		t.Fatalf("после нового подключения: %d, %v", id, err)
	}
	changed := req
	changed.SHA256 = sha256.Sum256([]byte("else"))
	if _, err := reg.Register(ctx, changed); !errors.Is(err, storage.ErrOriginalConflict) {
		t.Fatalf("конфликт: %v", err)
	}
	changed = req
	changed.Key = testOriginalKey(t)
	if _, err := reg.Register(ctx, changed); !errors.Is(err, storage.ErrOriginalConflict) {
		t.Fatalf("подмена ключа: %v", err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*), min(state) FROM processing_tasks WHERE meeting_id=$1", meetingID).Scan(&count, &state); err != nil || count != 1 || state != "processing" {
		t.Fatalf("после повтора: задач %d, состояние %q, ошибка %v", count, state, err)
	}
	if got, err := reg.Original(ctx, req.Namespace, user.ID, meetingID); got != key || err != nil {
		t.Fatalf("свой оригинал: %x, %v", got, err)
	}
	for _, scope := range []struct {
		namespace string
		owner     int64
		id        int64
	}{{"other", user.ID, meetingID}, {req.Namespace, user.ID + 1, meetingID}, {req.Namespace, user.ID, -1}} {
		if _, err := reg.Original(ctx, scope.namespace, scope.owner, scope.id); !errors.Is(err, storage.ErrOriginalNotFound) {
			t.Fatalf("недоступная встреча: %v", err)
		}
	}

	// После смены хранилища тот же ключ доставки начинает новую встречу.
	fresh := req
	fresh.Namespace = "fresh-dataset"
	fresh.Key = testOriginalKey(t)
	if id, err := reg.Register(ctx, fresh); err != nil || id == meetingID || id <= 0 {
		t.Fatalf("регистрация в новом наборе данных: %d, %v", id, err)
	}
}
