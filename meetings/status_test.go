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
	failure := errors.New("storage error")
	for _, tc := range []struct {
		name string
		want meetings.MeetingStatus
		err  error
	}{
		{"uploaded", meetings.MeetingStatus{MeetingID: meetingID, State: meetings.StateUploaded, CreatedAt: created, StateChangedAt: created}, nil},
		{"created", meetings.MeetingStatus{MeetingID: meetingID, State: meetings.StateCreated, CreatedAt: created, StateChangedAt: created}, nil},
		{"failed", meetings.MeetingStatus{MeetingID: meetingID, State: meetings.StateFailed, CreatedAt: created, StateChangedAt: created.Add(time.Minute), ErrorMessage: "transcription failed"}, nil},
		{"legacy", meetings.MeetingStatus{MeetingID: meetingID, State: meetings.StateProcessing, CreatedAt: created}, nil},
		{"not_found", meetings.MeetingStatus{}, storage.ErrMeetingNotFound},
		{"storage_error", meetings.MeetingStatus{}, failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			metadata := statusMetadata{read: func(gotCtx context.Context, id int64) (storage.StatusRecord, error) {
				calls++
				if gotCtx != ctx || id != meetingID {
					t.Fatalf("unexpected context or meeting ID %d", id)
				}
				return storage.StatusRecord{
					MeetingID: meetingID, State: string(tc.want.State), CreatedAt: tc.want.CreatedAt,
					StateChangedAt: tc.want.StateChangedAt, ErrorMessage: tc.want.ErrorMessage,
				}, tc.err
			}}
			got, err := recordingService(t, meetings.RecordingConfig{Files: memoryFiles{}, Metadata: metadata}).Status(ctx, meetingID)
			if got != tc.want || !errors.Is(err, tc.err) || calls != 1 {
				t.Fatalf("got %+v, error %v, %d calls; want %+v, error %v, one call", got, err, calls, tc.want, tc.err)
			}
		})
	}
}

func TestServiceStatusReflectsNewlyClaimedMeeting(t *testing.T) {
	const firstID, secondID, thirdID int64 = 41, 42, 43

	created := time.Unix(1000, 0).UTC()
	started := created.Add(time.Minute)
	later := started.Add(time.Minute)
	records := map[int64]storage.StatusRecord{
		firstID:  {MeetingID: firstID, State: "processing", CreatedAt: created, StateChangedAt: started},
		secondID: {MeetingID: secondID, State: "processing", CreatedAt: created, StateChangedAt: started},
		thirdID:  {MeetingID: thirdID, State: "created", CreatedAt: created, StateChangedAt: created},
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
		want := meetings.MeetingStatus{MeetingID: id, State: state, CreatedAt: created, StateChangedAt: changedAt}
		if err != nil || got != want {
			t.Fatalf("meeting %d: got %+v, error %v, want %+v", id, got, err, want)
		}
	}

	check(firstID, meetings.StateProcessing, started)
	check(secondID, meetings.StateProcessing, started)
	check(thirdID, meetings.StateCreated, created)

	records[thirdID] = storage.StatusRecord{MeetingID: thirdID, State: "processing", CreatedAt: created, StateChangedAt: later}
	check(thirdID, meetings.StateProcessing, later)
}
