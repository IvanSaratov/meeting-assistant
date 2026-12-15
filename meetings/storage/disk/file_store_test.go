package disk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

func TestCopyVerified(t *testing.T) {
	const content = "abc"
	wantDigest := sha256.Sum256([]byte(content))
	for _, tc := range []struct {
		name string
		body string
		size int64
		ok   bool
	}{
		{"unchanged", content, 3, true},
		{"wrong size", content, 4, false},
		{"different bytes", "xyz", 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dst bytes.Buffer
			err := copyVerified(&dst, strings.NewReader(tc.body), tc.size, wantDigest)
			if (err == nil) != tc.ok || dst.String() != tc.body {
				t.Fatalf("copied %q, error %v", dst.String(), err)
			}
		})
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

func TestCheck(t *testing.T) {
	store, err := NewFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	key := storage.FileKey{1}
	if err := store.Check(ctx, key); !errors.Is(err, storage.ErrFileNotFound) {
		t.Fatalf("missing file: %v", err)
	}
	if err := store.Put(ctx, key, strings.NewReader("a"), 1, sha256.Sum256([]byte("a"))); err != nil {
		t.Fatal(err)
	}
	if err := store.Check(ctx, key); err != nil {
		t.Fatal(err)
	}
}
