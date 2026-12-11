package meetings_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"testing"
	"testing/iotest"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

func sampleWAV(size int) []byte {
	b := make([]byte, size)
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(size-8))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], 8000)
	binary.LittleEndian.PutUint32(b[28:], 16000)
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(size-44))
	return b
}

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

func (files memoryFiles) Open(_ context.Context, key storage.FileKey) (io.ReadCloser, error) {
	body, ok := files[key]
	if !ok {
		return nil, storage.ErrFileNotFound
	}
	return io.NopCloser(bytes.NewReader(body)), nil
}

// Имитирует потерю ответа на регистрацию до или после фиксации встречи.
type registrationProbe struct {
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

func (r *registrationProbe) FileKey(_ context.Context, ownerID, id int64) (storage.FileKey, error) {
	if id > 0 && id <= int64(len(r.registered)) {
		entry := r.registered[id-1]
		if entry.OwnerID == ownerID {
			return entry.Key, nil
		}
	}
	return storage.FileKey{}, storage.ErrFileNotFound
}

func (*registrationProbe) Status(context.Context, int64, int64) (storage.StatusRecord, error) {
	return storage.StatusRecord{}, errors.New("unexpected status lookup during recording upload")
}

func recordingService(t *testing.T, cfg meetings.RecordingConfig) *meetings.RecordingService {
	t.Helper()
	users := userStoreFunc(func(ctx context.Context, identity meetings.Identity) (meetings.User, error) {
		id := int64(11)
		if identity.Source != "cli" {
			id = 12
		}
		return meetings.User{ID: id, Identity: identity}, nil
	})
	service, err := meetings.NewRecordingService(users, cfg)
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
	owner := meetings.Identity{Source: "cli", ExternalID: "17"}
	body := sampleWAV(46)
	id, err := first.AcceptRecording(ctx, owner, "msg-1", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	cfg.Metadata = &registrationProbe{}
	second := recordingService(t, cfg)
	if _, err := second.OpenRecording(ctx, owner, id); !errors.Is(err, storage.ErrFileNotFound) {
		t.Fatalf("lookup in a different metadata store: expected ErrFileNotFound, got %v", err)
	}
	cfg.Files = make(memoryFiles)
	independent := recordingService(t, cfg)
	changed := bytes.Clone(body)
	changed[44]++
	if _, err := independent.AcceptRecording(ctx, owner, "msg-1", bytes.NewReader(changed)); err != nil {
		t.Fatalf("upload to independent stores: %v", err)
	}
	file, err := first.OpenRecording(ctx, owner, id)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	got, err := io.ReadAll(file)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("reading the recording from the original store: %v", err)
	}
}

func TestRecordingKeysPreserveIdentityAndDeliveryBoundaries(t *testing.T) {
	service := recordingService(t, meetings.RecordingConfig{Files: make(memoryFiles), Metadata: &registrationProbe{}})
	for i, tc := range []struct {
		source, externalID, delivery string
	}{
		{"app", "123", "45"},
		{"app1", "23", "45"},
		{"app", "12", "345"},
		{"app", "12", "45"},
	} {
		body := sampleWAV(46)
		body[44] = byte(i)
		owner := meetings.Identity{Source: tc.source, ExternalID: tc.externalID}
		if _, err := service.AcceptRecording(context.Background(), owner, tc.delivery, bytes.NewReader(body)); err != nil {
			t.Fatalf("delivery %q for owner %+v: %v", tc.delivery, owner, err)
		}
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
			owner := meetings.Identity{Source: "cli", ExternalID: "17"}
			other := meetings.Identity{Source: "vk", ExternalID: "17"}
			body := sampleWAV(46)
			if _, err := first.AcceptRecording(ctx, owner, "msg-1", bytes.NewReader(body)); !errors.Is(err, lostReply) {
				t.Fatalf("expected a lost reply, got %v", err)
			}
			second := recordingService(t, cfg)
			changed := bytes.Clone(body)
			changed[44]++
			if _, err := second.AcceptRecording(ctx, owner, "msg-1", bytes.NewReader(changed)); !errors.Is(err, storage.ErrFileConflict) {
				t.Fatalf("changed recording after failure: expected ErrFileConflict, got %v", err)
			}
			if _, err := second.AcceptRecording(ctx, owner, "msg-1", bytes.NewBufferString("новое содержимое")); !errors.Is(err, storage.ErrFileConflict) {
				t.Fatalf("different format under the same key: expected ErrFileConflict, got %v", err)
			}
			if registry.calls != 1 {
				t.Fatal("registration attempted after a file conflict")
			}
			id, err := second.AcceptRecording(ctx, owner, "msg-1", bytes.NewReader(body))
			if err != nil || id != 1 || len(registry.registered) != 1 {
				t.Fatalf("retry: id=%d, error %v", id, err)
			}
			file, err := second.OpenRecording(ctx, owner, id)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(file)
			file.Close()
			if err != nil || !bytes.Equal(got, body) {
				t.Fatalf("failed to recover original bytes: %v", err)
			}
			if _, err := second.OpenRecording(ctx, other, id); !errors.Is(err, storage.ErrFileNotFound) {
				t.Fatalf("opening another owner's meeting: expected ErrFileNotFound, got %v", err)
			}
			otherID, err := second.AcceptRecording(ctx, other, "msg-1", bytes.NewReader(changed))
			if err != nil || otherID == id {
				t.Fatalf("recording for a different owner: id=%d, error %v", otherID, err)
			}
			newID, err := second.AcceptRecording(ctx, owner, "msg-2", bytes.NewReader(body))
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
	service := recordingService(t, meetings.RecordingConfig{Files: store, Metadata: registry, TempDir: temp})
	user := meetings.Identity{Source: "cli", ExternalID: "7"}
	const limit = 5 << 20
	exact := sampleWAV(limit)
	broken := errors.New("upload interrupted")
	for _, tc := range []struct {
		body io.Reader
		want error
	}{
		{bytes.NewReader(nil), meetings.ErrUnsupportedFormat},
		{bytes.NewBufferString("document.txt"), meetings.ErrUnsupportedFormat},
		{io.MultiReader(bytes.NewReader(exact), bytes.NewBufferString("x")), meetings.ErrRecordingTooLarge},
		{io.MultiReader(bytes.NewReader(sampleWAV(46)), iotest.ErrReader(broken)), broken},
	} {
		if _, err := service.AcceptRecording(ctx, user, "key", tc.body); !errors.Is(err, tc.want) {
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
	if _, err := service.AcceptRecording(ctx, user, "exact", bytes.NewReader(exact)); err != nil {
		t.Fatal(err)
	}
	if reg := registry.registered[0]; reg.Size != limit || reg.Format != "wav" {
		t.Fatalf("unexpected recording metadata: %+v", reg)
	}
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }

func TestAcceptRecordingHonorsConfiguredLimitAndCancellation(t *testing.T) {
	store := make(memoryFiles)
	registry := &registrationProbe{}
	service := recordingService(t, meetings.RecordingConfig{
		Files: store, Metadata: registry, MaxBytes: 46,
	})
	user := meetings.Identity{Source: "cli", ExternalID: "7"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src := readFunc(func(p []byte) (int, error) {
		cancel()
		return copy(p, sampleWAV(46)), io.EOF
	})
	if _, err := service.AcceptRecording(ctx, user, "key", src); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation during read: expected context.Canceled, got %v", err)
	}
	if _, err := service.AcceptRecording(context.Background(), user, "key", bytes.NewReader(sampleWAV(48))); !errors.Is(err, meetings.ErrRecordingTooLarge) {
		t.Fatalf("configured size limit: expected ErrRecordingTooLarge, got %v", err)
	}
	if len(store) != 0 || registry.calls != 0 {
		t.Fatalf("after rejection: %d files, %d registrations", len(store), registry.calls)
	}
	if _, err := service.AcceptRecording(context.Background(), user, "key", bytes.NewReader(sampleWAV(46))); err != nil {
		t.Fatal(err)
	}
}
