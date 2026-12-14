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

func TestSaveTextKeepsOriginalAndResultsSeparate(t *testing.T) {
	ctx := context.Background()
	files, err := disk.NewFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	service := RecordingService{config: RecordingConfig{Files: files}}
	const original = "recording\x00\xff"
	const transcript = "Встреча в пятницу.\r\nНачало в 10:00.\n"
	// Клиент может прислать строку, совпадающую с данными для ключа результата.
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
		file, err := files.Open(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(file)
		file.Close()
		if err != nil || string(got) != expected {
			t.Fatalf("reading %s: got %q, %v; want %q", key, got, err, expected)
		}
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
