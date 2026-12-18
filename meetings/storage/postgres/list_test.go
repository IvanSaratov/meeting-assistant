package postgres

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

func TestListSavedMeetings(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db := testDB(t)
	db.SetMaxOpenConns(1)
	store := NewMetadataStore(db)
	service := recordingService(t, db)
	if items, err := service.List(ctx); err != nil || len(items) != 0 {
		t.Fatalf("empty database: got %+v, %v", items, err)
	}
	upload := func(key string) int64 {
		t.Helper()
		id, err := service.AcceptRecording(ctx, key, strings.NewReader("audio"))
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	complete := func(id int64, op worker.Operation, text string) {
		t.Helper()
		if _, err := store.Enqueue(ctx, id, op); err != nil {
			t.Fatal(err)
		}
		if err := service.CompleteTask(ctx, claimTask(t, store), text); err != nil {
			t.Fatal(err)
		}
	}
	uploaded, transcribed, completed := upload("a"), upload("b"), upload("c")
	complete(transcribed, worker.OperationTranscribe, strings.Repeat(" ", 1000)+"Обсудили\n\t сроки.  ")
	if _, err := store.Enqueue(ctx, transcribed, worker.OperationSummarize); err != nil {
		t.Fatal(err)
	}
	if err := store.FailTask(ctx, claimTask(t, store), "timeout"); err != nil {
		t.Fatal(err)
	}
	complete(completed, worker.OperationTranscribe, "Полный текст встречи.")
	complete(completed, worker.OperationSummarize, "Срок согласован.")

	// Описания должны остаться доступны и после потери файлов с полными текстами.
	if _, err := db.ExecContext(ctx, "DELETE FROM recording_originals"); err != nil {
		t.Fatal(err)
	}
	// У двух новых встреч одна дата, у самой старой — наибольший ID.
	_, err := db.ExecContext(ctx, `UPDATE meetings SET created_at =
		CASE WHEN id = $1 THEN TIMESTAMPTZ '2026-01-01' ELSE TIMESTAMPTZ '2026-01-02' END`, completed)
	if err != nil {
		t.Fatal(err)
	}
	reader := recordingService(t, db)
	items, err := reader.List(ctx)
	if err != nil || len(items) != 3 {
		t.Fatalf("got %d meetings, %v; want three", len(items), err)
	}
	for i, want := range []struct {
		id          int64
		description string
	}{
		{transcribed, "Обсудили сроки."},
		{uploaded, ""},
		{completed, "Срок согласован."},
	} {
		status, err := reader.Status(ctx, want.id)
		if err != nil || items[i].MeetingStatus != status || items[i].Description != want.description {
			t.Errorf("item %d: got %+v; want %+v, %q, error %v", i, items[i], status, want.description, err)
		}
	}
}
