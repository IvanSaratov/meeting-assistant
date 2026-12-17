package postgres

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"testing"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/waveform"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
)

func TestWaveformRegistrationRollback(t *testing.T) {
	db := testDB(t)
	if _, err := db.Exec("ALTER TABLE meeting_waveforms ADD CHECK (false)"); err != nil {
		t.Fatal(err)
	}
	store := NewMetadataStore(db)
	r := storage.RecordingRegistration{Key: storage.FileKey{1}, Size: 1}
	if _, err := store.Register(t.Context(), r); pq.As(err, pqerror.CheckViolation) == nil {
		t.Fatalf("registration: got %v, want check violation", err)
	}
	items, err := store.List(t.Context())
	if err != nil || len(items) != 0 {
		t.Fatalf("after failed registration: got %d meetings, %v", len(items), err)
	}
}

func TestWaveformPublication(t *testing.T) {
	ctx := t.Context()
	store := NewMetadataStore(testDB(t))
	r := storage.RecordingRegistration{Key: storage.FileKey{1}, Size: 1}
	id := concurrentResult(t, func() (int64, error) { return store.Register(ctx, r) })
	second := register(t, store, storage.RecordingRegistration{Key: storage.FileKey{2}, Size: 2})
	before, err := store.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	next := func(wantID, attempt int64) waveform.Job {
		t.Helper()
		job, ok, err := store.NextWaveform(ctx)
		if err != nil || !ok || job.MeetingID != wantID || job.Attempt != attempt {
			t.Fatalf("NextWaveform: got %+v, %t, %v; want meeting %d attempt %d", job, ok, err, wantID, attempt)
		}
		return job
	}
	first := next(id, 1)
	retry := next(id, 2)
	data := waveform.Data{DurationMS: 30, Peaks: []byte{0, 255, 128}}
	if err := store.SaveWaveform(ctx, first, data); err != nil {
		t.Fatal(err)
	}
	if err := store.FailWaveform(ctx, first); err != nil {
		t.Fatal(err)
	}
	if state, got, err := store.Waveform(ctx, id); err != nil || state != "pending" || got.DurationMS != 0 || got.Peaks != nil {
		t.Fatalf("stale attempt changed waveform: %s, %+v, %v", state, got, err)
	}

	if err := store.SaveWaveform(ctx, retry, data); err != nil {
		t.Fatal(err)
	}
	// Повторная доставка и запоздавшая ошибка не должны сбросить готовую волну.
	if again := register(t, store, r); again != id {
		t.Fatalf("duplicate upload returned meeting %d, want %d", again, id)
	}
	if err := store.FailWaveform(ctx, retry); err != nil {
		t.Fatal(err)
	}
	state, got, err := store.Waveform(ctx, id)
	if err != nil || state != "ready" || got.DurationMS != data.DurationMS || !bytes.Equal(got.Peaks, data.Peaks) {
		t.Fatalf("published waveform: %s, %+v, %v", state, got, err)
	}
	if err := store.FailWaveform(ctx, next(second, 1)); err != nil {
		t.Fatal(err)
	}
	if state, got, err := store.Waveform(ctx, second); err != nil || state != "unavailable" || got.Peaks != nil {
		t.Fatalf("failed waveform: %s, %+v, %v", state, got, err)
	}
	if _, ok, err := store.NextWaveform(ctx); err != nil || ok {
		t.Fatalf("expected an empty queue, got %t, %v", ok, err)
	}
	if after, err := store.List(ctx); err != nil || !slices.Equal(before, after) {
		t.Fatalf("meeting statuses changed after waveform processing: %v", err)
	}
}

func TestWaveformMissing(t *testing.T) {
	db := testDB(t)
	store := NewMetadataStore(db)
	var id int64
	key := storage.FileKey{1}
	const insert = "INSERT INTO meetings (original_key, sha256, size_bytes) VALUES ($1, $1, 1) RETURNING id"
	if err := db.QueryRow(insert, key[:]).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if state, _, err := store.Waveform(t.Context(), id); err != nil || state != "unavailable" {
		t.Fatalf("old meeting: got %s, %v", state, err)
	}
	if _, _, err := store.Waveform(t.Context(), id+1); !errors.Is(err, storage.ErrMeetingNotFound) {
		t.Fatalf("missing meeting: got %v, want ErrMeetingNotFound", err)
	}
}

func TestWaveformConstraints(t *testing.T) {
	store := NewMetadataStore(testDB(t))
	id := register(t, store, storage.RecordingRegistration{Key: storage.FileKey{1}, Size: 1})
	for _, tc := range []struct {
		state string
		ms    any
		peaks []byte
	}{
		{"pending", 1, nil},
		{"unavailable", nil, []byte{1}},
		{"ready", nil, []byte{1}},
		{"ready", 0, []byte{1}},
		{"ready", 1, nil},
		{"ready", 1, []byte{}},
		{"ready", 1, make([]byte, 2049)},
	} {
		_, err := store.db.Exec(`UPDATE meeting_waveforms SET state = $2, duration_ms = $3, peaks = $4
			WHERE meeting_id = $1`, id, tc.state, tc.ms, tc.peaks)
		if pq.As(err, pqerror.CheckViolation) == nil {
			t.Errorf("%s waveform with %v ms and %d peaks: got %v, want check violation", tc.state, tc.ms, len(tc.peaks), err)
		}
	}
}

func TestWaveformConnectionLost(t *testing.T) {
	db, mock := mockDatabase(t)
	mock.ExpectExec("UPDATE meeting_waveforms").WillReturnError(io.ErrUnexpectedEOF)
	job := waveform.Job{MeetingID: 1, Attempt: 2}
	data := waveform.Data{DurationMS: 30, Peaks: []byte{0, 255, 128}}
	err := NewMetadataStore(db).SaveWaveform(t.Context(), job, data)
	if !errors.Is(err, storage.ErrDatabaseUnavailable) || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("lost reply: %v", err)
	}
}
