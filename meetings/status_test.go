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

func TestServiceStatus(t *testing.T) {
	const meetingID int64 = 41

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	created := time.Unix(1000, 0).UTC()
	first := created.Add(time.Minute)
	second := first.Add(time.Minute)
	transcribed := storage.OperationRecord{State: "transcribed", StateChangedAt: first}
	ready := meetings.OperationStatus{State: meetings.StateTranscribed, StateChangedAt: first}
	idle := meetings.OperationStatus{State: meetings.StateNotStarted}
	for _, tc := range []struct {
		name                           string
		transcription, summary         storage.OperationRecord
		wantTranscription, wantSummary meetings.OperationStatus
		wantState                      meetings.MeetingState
		wantChangedAt                  time.Time
		wantError                      string
	}{
		{
			name: "uploaded", wantTranscription: idle, wantSummary: idle,
			wantState: meetings.StateUploaded, wantChangedAt: created,
		},
		{
			name:              "transcription queued",
			transcription:     storage.OperationRecord{TaskID: 53, State: "created", StateChangedAt: first},
			wantTranscription: meetings.OperationStatus{TaskID: 53, State: meetings.StateCreated, StateChangedAt: first},
			wantSummary:       idle, wantState: meetings.StateCreated, wantChangedAt: first,
		},
		{
			name:              "transcription running with summary queued",
			transcription:     storage.OperationRecord{State: "processing", StateChangedAt: first},
			summary:           storage.OperationRecord{State: "created", StateChangedAt: second},
			wantTranscription: meetings.OperationStatus{State: meetings.StateProcessing, StateChangedAt: first},
			wantSummary:       meetings.OperationStatus{State: meetings.StateCreated, StateChangedAt: second},
			wantState:         meetings.StateProcessing, wantChangedAt: second,
		},
		{
			name:              "transcription failed at unknown time",
			transcription:     storage.OperationRecord{State: "failed", ErrorMessage: "speech unavailable"},
			wantTranscription: meetings.OperationStatus{State: meetings.StateFailed, ErrorMessage: "speech unavailable"},
			wantSummary:       idle, wantState: meetings.StateFailed, wantError: "speech unavailable",
		},
		{
			name: "transcription ready", transcription: transcribed,
			wantTranscription: ready, wantSummary: idle,
			wantState: meetings.StateTranscribed, wantChangedAt: first,
		},
		{
			name: "summary queued", transcription: transcribed,
			summary:           storage.OperationRecord{State: "created", StateChangedAt: second},
			wantTranscription: ready, wantSummary: meetings.OperationStatus{State: meetings.StateCreated, StateChangedAt: second},
			wantState: meetings.StateCreated, wantChangedAt: second,
		},
		{
			name: "summary running", transcription: transcribed,
			summary:           storage.OperationRecord{State: "processing", StateChangedAt: second},
			wantTranscription: ready, wantSummary: meetings.OperationStatus{State: meetings.StateProcessing, StateChangedAt: second},
			wantState: meetings.StateProcessing, wantChangedAt: second,
		},
		{
			name: "summary failed", transcription: transcribed,
			summary:           storage.OperationRecord{State: "failed", StateChangedAt: second, ErrorMessage: "timeout"},
			wantTranscription: ready, wantSummary: meetings.OperationStatus{State: meetings.StateFailed, StateChangedAt: second, ErrorMessage: "timeout"},
			wantState: meetings.StateFailed, wantChangedAt: second, wantError: "timeout",
		},
		{
			name: "summary failed without reason or time", transcription: transcribed,
			summary:           storage.OperationRecord{State: "failed"},
			wantTranscription: ready, wantSummary: meetings.OperationStatus{State: meetings.StateFailed, ErrorMessage: "no failure reason was recorded"},
			wantState: meetings.StateFailed, wantChangedAt: first, wantError: "no failure reason was recorded",
		},
		{
			name:              "failure remains visible while another operation runs",
			transcription:     storage.OperationRecord{State: "processing", StateChangedAt: second},
			summary:           storage.OperationRecord{State: "failed", StateChangedAt: first, ErrorMessage: "timeout"},
			wantTranscription: meetings.OperationStatus{State: meetings.StateProcessing, StateChangedAt: second},
			wantSummary:       meetings.OperationStatus{State: meetings.StateFailed, StateChangedAt: first, ErrorMessage: "timeout"},
			wantState:         meetings.StateFailed, wantChangedAt: second, wantError: "timeout",
		},
		{
			name:              "both failed with different reasons",
			transcription:     storage.OperationRecord{State: "failed", StateChangedAt: second, ErrorMessage: "speech failed"},
			summary:           storage.OperationRecord{State: "failed", StateChangedAt: first, ErrorMessage: "summary failed"},
			wantTranscription: meetings.OperationStatus{State: meetings.StateFailed, StateChangedAt: second, ErrorMessage: "speech failed"},
			wantSummary:       meetings.OperationStatus{State: meetings.StateFailed, StateChangedAt: first, ErrorMessage: "summary failed"},
			wantState:         meetings.StateFailed, wantChangedAt: second, wantError: "speech failed",
		},
		{
			name: "both ready after retry", transcription: transcribed,
			summary:           storage.OperationRecord{State: "summarized", StateChangedAt: second, ErrorMessage: "old error"},
			wantTranscription: ready, wantSummary: meetings.OperationStatus{State: meetings.StateSummarized, StateChangedAt: second},
			wantState: meetings.StateCompleted, wantChangedAt: second,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			metadata := statusMetadata{read: func(gotCtx context.Context, id int64) (storage.StatusRecord, error) {
				calls++
				if gotCtx != ctx || id != meetingID {
					t.Fatalf("unexpected context or meeting ID %d", id)
				}
				return storage.StatusRecord{
					MeetingID: meetingID, CreatedAt: created, Transcription: tc.transcription, Summary: tc.summary,
				}, nil
			}}
			got, err := recordingService(t, meetings.RecordingConfig{Files: memoryFiles{}, Metadata: metadata}).Status(ctx, meetingID)
			want := meetings.MeetingStatus{
				MeetingID: meetingID, CreatedAt: created, State: tc.wantState, StateChangedAt: tc.wantChangedAt,
				ErrorMessage: tc.wantError, Transcription: tc.wantTranscription, Summary: tc.wantSummary,
			}
			if got != want || err != nil || calls != 1 {
				t.Fatalf("got %+v, error %v, %d calls; want %+v, one call", got, err, calls, want)
			}
		})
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

func TestServiceStatusReflectsNewlyClaimedMeeting(t *testing.T) {
	const firstID, secondID, thirdID int64 = 41, 42, 43

	created := time.Unix(1000, 0).UTC()
	started := created.Add(time.Minute)
	later := started.Add(time.Minute)
	records := map[int64]storage.StatusRecord{
		firstID:  {MeetingID: firstID, CreatedAt: created, Transcription: storage.OperationRecord{State: "processing", StateChangedAt: started}},
		secondID: {MeetingID: secondID, CreatedAt: created, Transcription: storage.OperationRecord{State: "processing", StateChangedAt: started}},
		thirdID:  {MeetingID: thirdID, CreatedAt: created, Transcription: storage.OperationRecord{State: "created", StateChangedAt: created}},
	}
	metadata := statusMetadata{read: func(_ context.Context, id int64) (storage.StatusRecord, error) {
		record, ok := records[id]
		if !ok {
			return storage.StatusRecord{}, storage.ErrMeetingNotFound
		}
		return record, nil
	}}
	service := recordingService(t, meetings.RecordingConfig{Files: memoryFiles{}, Metadata: metadata})
	check := func(id int64, state meetings.MeetingState, changedAt time.Time) {
		t.Helper()
		got, err := service.Status(context.Background(), id)
		if err != nil || got.MeetingID != id || got.State != state || got.StateChangedAt != changedAt {
			t.Fatalf("meeting %d: got %+v, error %v, want %s at %s", id, got, err, state, changedAt)
		}
	}

	check(firstID, meetings.StateProcessing, started)
	check(secondID, meetings.StateProcessing, started)
	check(thirdID, meetings.StateCreated, created)

	records[thirdID] = storage.StatusRecord{MeetingID: thirdID, CreatedAt: created, Transcription: storage.OperationRecord{State: "processing", StateChangedAt: later}}
	check(thirdID, meetings.StateProcessing, later)
}
