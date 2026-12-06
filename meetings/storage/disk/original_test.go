package disk_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage/disk"
)

func TestConcurrentPutKeepsWinningOriginalAcrossReopen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "originals")
	store, err := disk.NewOriginalStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	key := storage.OriginalKey{1}
	type result struct {
		body string
		err  error
	}
	start := make(chan struct{})
	results := make(chan result, 10)
	for i := 0; i < cap(results); i++ {
		body := []string{"abc", "xyz"}[i%2]
		go func() {
			<-start
			err := store.Put(ctx, key, strings.NewReader(body), int64(len(body)), sha256.Sum256([]byte(body)))
			results <- result{body, err}
		}()
	}
	close(start)
	got := make([]result, cap(results))
	for i := range got {
		got[i] = <-results
	}
	reopened, err := disk.NewOriginalStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	r, err := reopened.Open(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	saved, err := io.ReadAll(r)
	if err != nil || (string(saved) != "abc" && string(saved) != "xyz") {
		t.Fatalf("read %q, err %v", saved, err)
	}
	for _, result := range got {
		var want error
		if result.body != string(saved) {
			want = storage.ErrOriginalConflict
		}
		if !errors.Is(result.err, want) {
			t.Errorf("Put(%q) = %v, want %v", result.body, result.err, want)
		}
	}
}

type failingSource struct {
	reader      *strings.Reader
	afterPrefix func() error
}

func (s failingSource) Read(p []byte) (int, error) {
	if s.reader.Len() == 0 {
		return 0, s.afterPrefix()
	}
	return s.reader.Read(p)
}

func (s failingSource) Seek(offset int64, whence int) (int64, error) {
	return s.reader.Seek(offset, whence)
}

func TestFailedWriteNeverPublishesPrefix(t *testing.T) {
	dir := t.TempDir()
	store, err := disk.NewOriginalStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	key := storage.OriginalKey{2}
	sourceErr := errors.New("source disconnected")
	src := failingSource{strings.NewReader("a"), func() error {
		if _, err := store.Open(ctx, key); !errors.Is(err, storage.ErrOriginalNotFound) {
			t.Errorf("Open during Put = %v", err)
		}
		return sourceErr
	}}
	err = store.Put(ctx, key, src, 3, sha256.Sum256([]byte("abc")))
	if !errors.Is(err, sourceErr) {
		t.Fatalf("Put = %v, want source error", err)
	}
	if _, err := store.Open(ctx, key); !errors.Is(err, storage.ErrOriginalNotFound) {
		t.Errorf("Open after failure = %v", err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Errorf("after failure directory contains %v, err %v", files, err)
	}
}
