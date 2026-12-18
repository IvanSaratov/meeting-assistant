package waveform

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

type testStore struct {
	next    func() (Job, bool, error)
	saved   Job
	data    Data
	failed  Job
	saveErr error
}

func (s *testStore) NextWaveform(context.Context) (Job, bool, error) {
	return s.next()
}

func (s *testStore) SaveWaveform(_ context.Context, job Job, data Data) error {
	s.saved, s.data = job, data
	return s.saveErr
}

func (s *testStore) FailWaveform(_ context.Context, job Job) error {
	s.failed = job
	return nil
}

func TestWaveformWorker(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	first := Job{MeetingID: 1, Attempt: 1}
	second := Job{MeetingID: 2, Attempt: 1}
	store := &testStore{saveErr: storage.ErrDatabaseUnavailable}
	calls := 0
	store.next = func() (Job, bool, error) {
		calls++
		switch calls {
		case 1:
			return first, true, nil
		case 2:
			return second, true, nil
		default:
			// Подтверждение потеряно, но результат уже в БД. Заново читать файл не нужно.
			cancel()
			return Job{}, false, nil
		}
	}
	reads := 0
	w := Worker{Store: store, TempDir: t.TempDir(), PollInterval: time.Hour}
	w.OpenRecording = func(ctx context.Context, id int64) (io.ReadCloser, error) {
		reads++
		if id == first.MeetingID {
			return io.NopCloser(bytes.NewReader([]byte("invalid"))), nil
		}
		return io.NopCloser(bytes.NewReader(wavePCM(16000, 1, make([]int16, 160)))), nil
	}
	w.Run(ctx)
	if calls != 3 || reads != 2 || store.failed != first || store.saved != second {
		t.Fatalf("polls=%d reads=%d failed=%+v saved=%+v", calls, reads, store.failed, store.saved)
	}
	if store.data.DurationMS != 10 || !bytes.Equal(store.data.Peaks, []byte{0}) {
		t.Fatalf("saved waveform: %+v", store.data)
	}
	if entries, err := os.ReadDir(w.TempDir); err != nil || len(entries) != 0 {
		t.Fatalf("temporary files left: %d, %v", len(entries), err)
	}
}

func TestWaveformReadFailure(t *testing.T) {
	job := Job{MeetingID: 7, Attempt: 1}
	store := new(testStore)
	w := Worker{Store: store, OpenRecording: func(context.Context, int64) (io.ReadCloser, error) {
		return nil, io.ErrUnexpectedEOF
	}}
	if err := w.process(t.Context(), job); !errors.Is(err, io.ErrUnexpectedEOF) || store.failed != (Job{}) {
		t.Fatalf("first read: %v, failed=%+v", err, store.failed)
	}
	job.Attempt++
	if err := w.process(t.Context(), job); err != nil || store.failed != job {
		t.Fatalf("second read: %v, failed=%+v", err, store.failed)
	}
}

func TestWaveformInterrupted(t *testing.T) {
	for _, cause := range []error{storage.ErrDatabaseUnavailable, context.Canceled} {
		ctx, cancel := context.WithCancel(t.Context())
		store := new(testStore)
		w := Worker{Store: store, OpenRecording: func(context.Context, int64) (io.ReadCloser, error) {
			if cause == context.Canceled {
				cancel()
			}
			return nil, cause
		}}
		err := w.process(ctx, Job{MeetingID: 7, Attempt: 2})
		cancel()
		if !errors.Is(err, cause) || store.saved != (Job{}) || store.failed != (Job{}) {
			t.Fatalf("interrupted by %v: saved=%+v failed=%+v, %v", cause, store.saved, store.failed, err)
		}
	}
}
