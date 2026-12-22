package meetings

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage/disk"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

func resultFiles(t *testing.T) *disk.FileStore {
	t.Helper()
	files, err := disk.NewFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func checkStoredText(t *testing.T, files storage.FileStore, key storage.FileKey, want string) {
	t.Helper()
	file, err := files.Open(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	got, err := io.ReadAll(file)
	if err != nil || string(got) != want {
		t.Fatalf("reading %s: got %q, %v, want %q", key, got, err, want)
	}
}

func TestSaveTextKeepsOriginalAndResultsSeparate(t *testing.T) {
	ctx := t.Context()
	files := resultFiles(t)
	service := RecordingService{config: RecordingConfig{Files: files}}
	const original = "recording\x00\xff"
	const transcript = "Встреча в пятницу.\r\nНачало в 10:00.\n"
	// Намеренно берём для загрузки ту же строку, которую хеширует saveText.
	delivery := fmt.Sprintf("42:transcribe:%x", sha256.Sum256([]byte(transcript)))
	originalKey := storage.FileKey(sha256.Sum256([]byte(delivery)))
	if err := files.Put(ctx, originalKey, strings.NewReader(original), int64(len(original)), sha256.Sum256([]byte(original))); err != nil {
		t.Fatal(err)
	}

	want := map[storage.FileKey]string{originalKey: original}
	for _, tc := range []struct {
		meetingID int64
		operation worker.Operation
		text      string
	}{
		{42, worker.OperationTranscribe, transcript},
		{42, worker.OperationSummarize, "В пятницу в 10:00."},
		{42, worker.OperationSummarize, transcript},
		{43, worker.OperationTranscribe, transcript},
	} {
		task := worker.Task{MeetingID: tc.meetingID, Operation: tc.operation}
		key, err := service.saveText(ctx, task, tc.text)
		if err != nil {
			t.Fatal(err)
		}
		if _, exists := want[key]; exists {
			t.Fatalf("reused key %s for meeting %d, operation %s", key, task.MeetingID, task.Operation)
		}
		want[key] = tc.text
		again, err := service.saveText(ctx, task, tc.text)
		if err != nil || again != key {
			t.Fatalf("saving the same text twice: got %s, %v; want %s", again, err, key)
		}
	}
	for key, expected := range want {
		checkStoredText(t, files, key, expected)
	}
}

type failedTextStore struct {
	storage.FileStore
	err error
}

func (s failedTextStore) Put(context.Context, storage.FileKey, io.ReadSeeker, int64, [sha256.Size]byte) error {
	return s.err
}

func TestSaveTextDoesNotReturnKeyOnError(t *testing.T) {
	writeErr := errors.New("write failed")
	service := RecordingService{config: RecordingConfig{Files: failedTextStore{err: writeErr}}}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		ctx  context.Context
		op   worker.Operation
		want error
	}{
		{context.Background(), worker.OperationTranscribe, writeErr},
		{context.Background(), "unknown", worker.ErrInvalidOperation},
		{canceled, worker.OperationSummarize, context.Canceled},
	} {
		key, err := service.saveText(tc.ctx, worker.Task{MeetingID: 42, Operation: tc.op}, "text")
		if key != (storage.FileKey{}) || !errors.Is(err, tc.want) {
			t.Fatalf("saveText: got %s, %v; want empty key, %v", key, err, tc.want)
		}
	}
}

type resultMetadata struct {
	storage.MetadataStore
	complete func(worker.Task, storage.TaskResult) error
}

func (m resultMetadata) CompleteTask(_ context.Context, task worker.Task, result storage.TaskResult) error {
	return m.complete(task, result)
}

func TestCompleteTaskPublishesOnlySavedText(t *testing.T) {
	task := worker.Task{ID: 73, MeetingID: 42, Operation: worker.OperationTranscribe, Attempt: 2}
	const text = "Первая строка.\nПоследняя строка.\n"
	writeErr := errors.New("write failed")
	dbErr := errors.New("database response lost")
	for _, tc := range []struct {
		name      string
		files     storage.FileStore
		dbErr     error
		wantErr   error
		wantCalls int
	}{
		{"write failed", failedTextStore{err: writeErr}, nil, writeErr, 0},
		{"database error", resultFiles(t), dbErr, dbErr, 1},
		{"success", resultFiles(t), nil, nil, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			metadata := resultMetadata{complete: func(got worker.Task, result storage.TaskResult) error {
				calls++
				if got != task {
					t.Fatalf("publishing for task %+v, want %+v", got, task)
				}
				if result.Description != "Первая строка. После…" || result.DescriptionLimit != 21 {
					t.Fatalf("unexpected description %q with limit %d", result.Description, result.DescriptionLimit)
				}
				if tc.wantCalls == 0 {
					t.Fatal("published a result after a failed write")
				}
				checkStoredText(t, tc.files, result.Key, text)
				return tc.dbErr
			}}
			service := RecordingService{config: RecordingConfig{Files: tc.files, Metadata: metadata, DescriptionLength: 21}}
			err := service.CompleteTask(t.Context(), task, text)
			if !errors.Is(err, tc.wantErr) || calls != tc.wantCalls {
				t.Fatalf("got %v and %d publications, want %v and %d", err, calls, tc.wantErr, tc.wantCalls)
			}
		})
	}
}

func TestDescriptionLine(t *testing.T) {
	for _, tc := range []struct {
		text  string
		limit int
		want  string
	}{
		{"\t\u2003\n", 3, ""},
		{"  Я\u00a0\n📅  ", 3, "Я 📅"},
		{"Да нет", 4, "Да…"},
		{"Я иду", 1, "…"},
	} {
		got, err := descriptionLine(t.Context(), tc.text, tc.limit)
		if err != nil || got != tc.want {
			t.Errorf("descriptionLine(%q, %d) = %q, %v; want %q", tc.text, tc.limit, got, err, tc.want)
		}
	}
}

func TestDescriptionLineCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := descriptionLine(ctx, "", 160); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}
