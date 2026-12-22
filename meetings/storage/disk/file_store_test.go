package disk

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

func TestPutPublishesOnlyVerifiedContent(t *testing.T) {
	store, err := NewFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const content = "abc"
	digest := sha256.Sum256([]byte(content))
	key := storage.FileKey{1}
	for _, tc := range []struct {
		name, body string
		size       int64
	}{
		{"wrong size", content, 4},
		{"different bytes", "xyz", 3},
	} {
		if err := store.Put(t.Context(), key, strings.NewReader(tc.body), tc.size, digest); err == nil {
			t.Fatalf("%s: Put accepted invalid content", tc.name)
		}
		if err := store.Check(t.Context(), key); !errors.Is(err, storage.ErrFileNotFound) {
			t.Fatalf("%s: Check returned %v, want ErrFileNotFound", tc.name, err)
		}
	}
	if err := store.Put(t.Context(), key, strings.NewReader(content), 3, digest); err != nil {
		t.Fatal(err)
	}
	if err := store.Check(t.Context(), key); err != nil {
		t.Fatal(err)
	}
}

func TestCopyVerifiedPropagatesReadFailure(t *testing.T) {
	want := errors.New("source stream interrupted")
	src := io.MultiReader(strings.NewReader("a"), iotest.ErrReader(want))
	if err := copyVerified(io.Discard, src, 3, sha256.Sum256([]byte("abc"))); !errors.Is(err, want) {
		t.Fatalf("expected a source read error, got %v", err)
	}
}

func TestCanceledFileOperations(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	store := &FileStore{}
	key := storage.FileKey{1}
	if err := store.Put(ctx, key, strings.NewReader(""), 0, sha256.Sum256(nil)); !errors.Is(err, context.Canceled) {
		t.Fatalf("Put: %v", err)
	}
	if _, err := store.Open(ctx, key); !errors.Is(err, context.Canceled) {
		t.Fatalf("Open: %v", err)
	}
	if err := store.Check(ctx, key); !errors.Is(err, context.Canceled) {
		t.Fatalf("Check: %v", err)
	}
}
