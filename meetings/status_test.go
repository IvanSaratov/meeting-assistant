package meetings_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

// Подставляем только чтение статуса. Обращение к любому другому методу уронит тест.
type statusMetadata struct {
	storage.MetadataStore
	read func(context.Context, int64) (storage.StatusRecord, error)
}

func (m statusMetadata) Status(ctx context.Context, meetingID int64) (storage.StatusRecord, error) {
	return m.read(ctx, meetingID)
}

func storedMeeting(record storage.StatusRecord) statusMetadata {
	return statusMetadata{read: func(_ context.Context, id int64) (storage.StatusRecord, error) {
		if id != record.MeetingID {
			return storage.StatusRecord{}, storage.ErrMeetingNotFound
		}
		return record, nil
	}}
}

func TestServiceStatus(t *testing.T) {
	created := time.Unix(1000, 0).UTC()
	first, second := created.Add(time.Minute), created.Add(2*time.Minute)
	idle := storage.OperationRecord{}
	queued := storage.OperationRecord{TaskID: 53, State: "created", StateChangedAt: second}
	running := storage.OperationRecord{TaskID: 54, State: "processing", StateChangedAt: first}
	runningLater := storage.OperationRecord{TaskID: 54, State: "processing", StateChangedAt: second}
	transcribed := storage.OperationRecord{State: "transcribed", StateChangedAt: first}
	summarized := storage.OperationRecord{State: "summarized", StateChangedAt: second, ErrorMessage: "old error"}
	failed := storage.OperationRecord{State: "failed", StateChangedAt: first, ErrorMessage: "timeout"}
	laterFailure := storage.OperationRecord{State: "failed", StateChangedAt: second, ErrorMessage: "speech failed"}
	missingReason := storage.OperationRecord{State: "failed"}

	for _, tc := range []struct {
		transcription, summary storage.OperationRecord
		state                  meetings.MeetingState
		changed                time.Time
		reason                 string
	}{
		{idle, idle, meetings.StateUploaded, created, ""},
		{queued, idle, meetings.StateCreated, second, ""},
		{running, queued, meetings.StateProcessing, second, ""},
		{transcribed, idle, meetings.StateTranscribed, first, ""},
		{transcribed, queued, meetings.StateCreated, second, ""},
		{transcribed, runningLater, meetings.StateProcessing, second, ""},
		{transcribed, failed, meetings.StateFailed, first, "timeout"},
		{transcribed, missingReason, meetings.StateFailed, first, "no failure reason was recorded"},
		{missingReason, idle, meetings.StateFailed, time.Time{}, "no failure reason was recorded"},
		{runningLater, failed, meetings.StateFailed, second, "timeout"},
		{laterFailure, failed, meetings.StateFailed, second, "speech failed"},
		{transcribed, summarized, meetings.StateCompleted, second, ""},
	} {
		record := storage.StatusRecord{MeetingID: 41, CreatedAt: created, Transcription: tc.transcription, Summary: tc.summary}
		service := recordingService(t, meetings.RecordingConfig{Files: memoryFiles{}, Metadata: storedMeeting(record)})
		got, err := service.Status(t.Context(), record.MeetingID)
		if err != nil || got.MeetingID != record.MeetingID || got.CreatedAt != created ||
			got.State != tc.state || got.StateChangedAt != tc.changed || got.ErrorMessage != tc.reason {
			t.Errorf("transcription %q, summary %q: got %+v, %v; want %s at %v, %q",
				tc.transcription.State, tc.summary.State, got, err, tc.state, tc.changed, tc.reason)
		}
		if got.State == meetings.StateCompleted && (got.Summary.State != meetings.StateSummarized || got.Summary.ErrorMessage != "") {
			t.Errorf("summary after retry: %+v", got.Summary)
		}
	}
}

func TestStatusPropagatesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	metadata := statusMetadata{read: func(readCtx context.Context, _ int64) (storage.StatusRecord, error) {
		cancel()
		return storage.StatusRecord{}, readCtx.Err()
	}}
	service := recordingService(t, meetings.RecordingConfig{Files: memoryFiles{}, Metadata: metadata})
	if _, err := service.Status(ctx, 41); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation during status lookup, got %v", err)
	}
}

func TestServiceStatusErrors(t *testing.T) {
	for _, failure := range []error{storage.ErrMeetingNotFound, errors.New("storage error")} {
		metadata := statusMetadata{read: func(context.Context, int64) (storage.StatusRecord, error) {
			return storage.StatusRecord{}, failure
		}}
		service := recordingService(t, meetings.RecordingConfig{Files: memoryFiles{}, Metadata: metadata})
		if got, err := service.Status(context.Background(), 41); got != (meetings.MeetingStatus{}) || !errors.Is(err, failure) {
			t.Fatalf("got %+v, %v; want empty status, %v", got, err, failure)
		}
	}
}

func TestStatusAfterClaim(t *testing.T) {
	created := time.Unix(1000, 0).UTC()
	started := created.Add(time.Minute)
	queued := storage.OperationRecord{TaskID: 73, State: "created", StateChangedAt: created}
	active := storage.OperationRecord{TaskID: 74, State: "processing", StateChangedAt: started}
	tasks := map[int64]storage.OperationRecord{41: active, 42: queued}
	metadata := statusMetadata{read: func(_ context.Context, id int64) (storage.StatusRecord, error) {
		return storage.StatusRecord{MeetingID: id, CreatedAt: created, Transcription: tasks[id]}, nil
	}}
	service := recordingService(t, meetings.RecordingConfig{Files: memoryFiles{}, Metadata: metadata})
	check := func(id int64, want meetings.OperationStatus) {
		t.Helper()
		got, err := service.Status(t.Context(), id)
		if err != nil || got.MeetingID != id || got.State != want.State || got.StateChangedAt != want.StateChangedAt ||
			got.Transcription != want || got.Summary.State != meetings.StateNotStarted {
			t.Fatalf("meeting %d: got %+v, %v, want transcription %+v", id, got, err, want)
		}
	}
	check(41, meetings.OperationStatus{TaskID: 74, State: meetings.StateProcessing, StateChangedAt: started})
	check(42, meetings.OperationStatus{TaskID: 73, State: meetings.StateCreated, StateChangedAt: created})
	tasks[42] = storage.OperationRecord{TaskID: 73, State: "processing", StateChangedAt: started}
	check(42, meetings.OperationStatus{TaskID: 73, State: meetings.StateProcessing, StateChangedAt: started})
}
