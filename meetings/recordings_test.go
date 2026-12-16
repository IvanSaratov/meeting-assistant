package meetings_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"testing"
	"testing/iotest"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

type memoryFiles map[storage.FileKey][]byte

func (files memoryFiles) Put(_ context.Context, key storage.FileKey, src io.ReadSeeker, size int64, digest [sha256.Size]byte) error {
	body, err := io.ReadAll(src)
	if err != nil {
		return err
	}
	if int64(len(body)) != size || sha256.Sum256(body) != digest {
		return errors.New("content does not match the supplied size or SHA-256 hash")
	}
	if existing, ok := files[key]; ok && !bytes.Equal(existing, body) {
		return storage.ErrFileConflict
	}
	files[key] = body
	return nil
}

func (files memoryFiles) Check(_ context.Context, key storage.FileKey) error {
	if _, ok := files[key]; !ok {
		return storage.ErrFileNotFound
	}
	return nil
}

func (files memoryFiles) Open(ctx context.Context, key storage.FileKey) (io.ReadCloser, error) {
	if err := files.Check(ctx, key); err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(files[key])), nil
}

// Если ответ потерялся, клиент не знает, успела ли БД сохранить встречу.
type registrationProbe struct {
	storage.MetadataStore
	calls                 int
	failBefore, failAfter bool
	registered            []storage.RecordingRegistration
}

var lostReply = errors.New("database response lost")

func (r *registrationProbe) Register(_ context.Context, in storage.RecordingRegistration) (int64, error) {
	r.calls++
	if r.failBefore {
		r.failBefore = false
		return 0, lostReply
	}
	for i, entry := range r.registered {
		if entry == in {
			return int64(i + 1), nil
		}
	}
	r.registered = append(r.registered, in)
	if r.failAfter {
		r.failAfter = false
		return 0, lostReply
	}
	return int64(len(r.registered)), nil
}

func (r *registrationProbe) FileKey(_ context.Context, id int64) (storage.FileKey, error) {
	if id > 0 && id <= int64(len(r.registered)) {
		return r.registered[id-1].Key, nil
	}
	return storage.FileKey{}, storage.ErrFileNotFound
}

func recordingService(t *testing.T, cfg meetings.RecordingConfig) *meetings.RecordingService {
	t.Helper()
	service, err := meetings.NewRecordingService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func TestRecordingUsesConfiguredStores(t *testing.T) {
	files := make(memoryFiles)
	cfg := meetings.RecordingConfig{Files: files, Metadata: &registrationProbe{}}
	first := recordingService(t, cfg)
	ctx := context.Background()

	body := []byte("opaque recording bytes")
	id, err := first.AcceptRecording(ctx, "msg-1", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	cfg.Metadata = &registrationProbe{}
	second := recordingService(t, cfg)
	if _, err := second.OpenRecording(ctx, id); !errors.Is(err, storage.ErrFileNotFound) {
		t.Fatalf("lookup in a different metadata store: expected ErrFileNotFound, got %v", err)
	}
	cfg.Files = make(memoryFiles)
	independent := recordingService(t, cfg)
	changed := bytes.Clone(body)
	changed[0]++
	if _, err := independent.AcceptRecording(ctx, "msg-1", bytes.NewReader(changed)); err != nil {
		t.Fatalf("upload to independent stores: %v", err)
	}
	file, err := first.OpenRecording(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	got, err := io.ReadAll(file)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("reading the recording from the original store: %v", err)
	}
}

func TestAcceptRecordingRecoversOriginalAndMeetingAfterFailure(t *testing.T) {
	for _, after := range []bool{false, true} {
		label := "before commit"
		if after {
			label = "after commit"
		}
		t.Run(label, func(t *testing.T) {
			ctx := context.Background()
			files := make(memoryFiles)
			registry := &registrationProbe{failBefore: !after, failAfter: after}
			cfg := meetings.RecordingConfig{Files: files, Metadata: registry}
			first := recordingService(t, cfg)

			body := []byte("recording A")
			if _, err := first.AcceptRecording(ctx, "msg-1", bytes.NewReader(body)); !errors.Is(err, lostReply) {
				t.Fatalf("expected a lost reply, got %v", err)
			}
			second := recordingService(t, cfg)
			changed := []byte("recording B")
			if _, err := second.AcceptRecording(ctx, "msg-1", bytes.NewReader(changed)); !errors.Is(err, storage.ErrFileConflict) {
				t.Fatalf("changed recording after failure: expected ErrFileConflict, got %v", err)
			}
			if registry.calls != 1 {
				t.Fatal("registration attempted after a file conflict")
			}
			id, err := second.AcceptRecording(ctx, "msg-1", bytes.NewReader(body))
			if err != nil || id != 1 || len(registry.registered) != 1 {
				t.Fatalf("retry: id=%d, error %v", id, err)
			}
			file, err := second.OpenRecording(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(file)
			file.Close()
			if err != nil || !bytes.Equal(got, body) {
				t.Fatalf("failed to recover original bytes: %v", err)
			}
			newID, err := second.AcceptRecording(ctx, "msg-2", bytes.NewReader(body))
			if err != nil || newID == id {
				t.Fatalf("new delivery: id=%d, error %v", newID, err)
			}
		})
	}
}

func TestAcceptRecordingValidatesBeforePublishing(t *testing.T) {
	ctx := context.Background()
	temp := t.TempDir()
	store := make(memoryFiles)
	registry := &registrationProbe{}
	const limit = 1024
	service := recordingService(t, meetings.RecordingConfig{Files: store, Metadata: registry, TempDir: temp, MaxBytes: limit})

	exact := make([]byte, limit)
	broken := errors.New("upload interrupted")
	for _, tc := range []struct {
		body io.Reader
		want error
	}{
		{bytes.NewReader(nil), meetings.ErrRecordingEmpty},
		{io.MultiReader(bytes.NewReader(exact), bytes.NewBufferString("x")), meetings.ErrRecordingTooLarge},
		{io.MultiReader(bytes.NewBufferString("partial recording"), iotest.ErrReader(broken)), broken},
	} {
		if _, err := service.AcceptRecording(ctx, "key", tc.body); !errors.Is(err, tc.want) {
			t.Fatalf("got %v, want %v", err, tc.want)
		}
	}
	if len(store) != 0 || registry.calls != 0 {
		t.Fatal("invalid recording reached storage")
	}
	files, err := os.ReadDir(temp)
	if err != nil || len(files) != 0 {
		t.Fatalf("temporary directory after failure: entries %v, error %v", files, err)
	}
	if _, err := service.AcceptRecording(ctx, "exact", bytes.NewReader(exact)); err != nil {
		t.Fatal(err)
	}
	if reg := registry.registered[0]; reg.Key != sha256.Sum256([]byte("exact")) || reg.Size != limit || reg.SHA256 != sha256.Sum256(exact) {
		t.Fatalf("unexpected recording metadata: %+v", reg)
	}
	if files, err := os.ReadDir(temp); err != nil || len(files) != 0 {
		t.Fatalf("temporary directory after upload: entries %v, error %v", files, err)
	}
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }

func TestAcceptRecordingHonorsConfiguredLimitAndCancellation(t *testing.T) {
	store := make(memoryFiles)
	registry := &registrationProbe{}
	service := recordingService(t, meetings.RecordingConfig{
		Files: store, Metadata: registry, MaxBytes: 3,
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src := readFunc(func(p []byte) (int, error) {
		cancel()
		return copy(p, "abc"), io.EOF
	})
	if _, err := service.AcceptRecording(ctx, "key", src); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation during read: expected context.Canceled, got %v", err)
	}
	if _, err := service.AcceptRecording(context.Background(), "key", bytes.NewBufferString("abcd")); !errors.Is(err, meetings.ErrRecordingTooLarge) {
		t.Fatalf("configured size limit: expected ErrRecordingTooLarge, got %v", err)
	}
	if len(store) != 0 || registry.calls != 0 {
		t.Fatalf("after rejection: %d files, %d registrations", len(store), registry.calls)
	}
	if _, err := service.AcceptRecording(context.Background(), "key", bytes.NewBufferString("abc")); err != nil {
		t.Fatal(err)
	}
}
