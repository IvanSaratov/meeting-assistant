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
	read func(context.Context, string, int64, int64) (storage.StatusRecord, error)
}

func (m statusMetadata) Status(ctx context.Context, namespace string, ownerID, meetingID int64) (storage.StatusRecord, error) {
	return m.read(ctx, namespace, ownerID, meetingID)
}

func newStatusService(t *testing.T, namespace string, users meetings.UserStore, metadata statusMetadata) *meetings.Service {
	t.Helper()
	service, err := meetings.NewRecordingService(users, meetings.RecordingConfig{
		Namespace: namespace, Files: struct{ storage.FileStore }{}, Metadata: metadata,
	})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func TestServiceStatus(t *testing.T) {
	const ownerID, meetingID int64 = 12, 41
	owner := meetings.Identity{Source: "vk", ExternalID: "0042"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	created := time.Unix(1000, 0).UTC()
	failure := errors.New("ошибка хранилища")
	for _, tc := range []struct {
		name string
		want meetings.MeetingStatus
		err  error
	}{
		{"created", meetings.MeetingStatus{MeetingID: meetingID, State: meetings.StateCreated, CreatedAt: created, StateChangedAt: created}, nil},
		{"failed", meetings.MeetingStatus{MeetingID: meetingID, State: meetings.StateFailed, CreatedAt: created, StateChangedAt: created.Add(time.Minute), ErrorMessage: "Сбой распознавания"}, nil},
		{"legacy", meetings.MeetingStatus{MeetingID: meetingID, State: meetings.StateProcessing, CreatedAt: created}, nil},
		{"not_found", meetings.MeetingStatus{}, storage.ErrMeetingNotFound},
		{"storage_error", meetings.MeetingStatus{}, failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			users := userStoreFunc(func(gotCtx context.Context, identity meetings.Identity) (meetings.User, error) {
				if gotCtx != ctx || identity != owner {
					t.Fatalf("в хранилище профилей переданы неверный контекст или владелец: %+v", identity)
				}
				return meetings.User{ID: ownerID, Identity: identity}, nil
			})
			calls := 0
			metadata := statusMetadata{read: func(gotCtx context.Context, ns string, userID, id int64) (storage.StatusRecord, error) {
				calls++
				if gotCtx != ctx || ns != "work" || userID != ownerID || id != meetingID {
					t.Fatalf("неверный контекст или область запроса: %q, %d, %d", ns, userID, id)
				}
				return storage.StatusRecord{
					MeetingID: meetingID, State: string(tc.want.State), CreatedAt: tc.want.CreatedAt,
					StateChangedAt: tc.want.StateChangedAt, ErrorMessage: tc.want.ErrorMessage,
				}, tc.err
			}}
			got, err := newStatusService(t, "work", users, metadata).Status(ctx, owner, meetingID)
			if got != tc.want || !errors.Is(err, tc.err) || calls != 1 {
				t.Fatalf("получено %+v, ошибка %v, запросов %d; ожидалось %+v, %v", got, err, calls, tc.want, tc.err)
			}
		})
	}
}

func TestServiceStatusReflectsNewlyClaimedMeeting(t *testing.T) {
	const ownerID, firstID, secondID, thirdID int64 = 12, 41, 42, 43
	owner := meetings.Identity{Source: "vk", ExternalID: "17"}
	created := time.Unix(1000, 0).UTC()
	started := created.Add(time.Minute)
	later := started.Add(time.Minute)
	records := map[int64]storage.StatusRecord{
		firstID:  {MeetingID: firstID, State: "processing", CreatedAt: created, StateChangedAt: started},
		secondID: {MeetingID: secondID, State: "processing", CreatedAt: created, StateChangedAt: started},
		thirdID:  {MeetingID: thirdID, State: "created", CreatedAt: created, StateChangedAt: created},
	}
	users := userStoreFunc(func(context.Context, meetings.Identity) (meetings.User, error) {
		return meetings.User{ID: ownerID, Identity: owner}, nil
	})
	metadata := statusMetadata{read: func(_ context.Context, namespace string, userID, id int64) (storage.StatusRecord, error) {
		record, ok := records[id]
		if !ok || namespace != "work" || userID != ownerID {
			return storage.StatusRecord{}, storage.ErrMeetingNotFound
		}
		return record, nil
	}}
	service := newStatusService(t, "work", users, metadata)
	check := func(id int64, state meetings.TaskState, changedAt time.Time) {
		t.Helper()
		got, err := service.Status(context.Background(), owner, id)
		want := meetings.MeetingStatus{MeetingID: id, State: state, CreatedAt: created, StateChangedAt: changedAt}
		if err != nil || got != want {
			t.Fatalf("встреча %d: получили %+v, ошибка %v; ожидали %+v", id, got, err, want)
		}
	}

	check(firstID, meetings.StateProcessing, started)
	check(secondID, meetings.StateProcessing, started)
	check(thirdID, meetings.StateCreated, created)

	records[thirdID] = storage.StatusRecord{MeetingID: thirdID, State: "processing", CreatedAt: created, StateChangedAt: later}
	check(thirdID, meetings.StateProcessing, later)
}

func TestServiceStatusIsScopedOnEveryRead(t *testing.T) {
	ctx := context.Background()
	owner := meetings.Identity{Source: "vk", ExternalID: "42"}
	other := meetings.Identity{Source: "telegram", ExternalID: "42"}
	ids := map[meetings.Identity]int64{owner: 12, other: 13}
	users := userStoreFunc(func(_ context.Context, identity meetings.Identity) (meetings.User, error) {
		id, ok := ids[identity]
		if !ok {
			t.Fatalf("неизвестный владелец: %+v", identity)
		}
		return meetings.User{ID: id, Identity: identity}, nil
	})
	const meetingID int64 = 41
	created := time.Unix(1000, 0).UTC()
	record := storage.StatusRecord{
		MeetingID: meetingID, State: "failed", CreatedAt: created,
		StateChangedAt: created.Add(time.Minute), ErrorMessage: "Сбой распознавания",
	}
	reads := 0
	metadata := statusMetadata{read: func(_ context.Context, namespace string, ownerID, id int64) (storage.StatusRecord, error) {
		reads++
		if namespace == "work" && ownerID == ids[owner] && id == meetingID {
			return record, nil
		}
		return storage.StatusRecord{}, storage.ErrMeetingNotFound
	}}
	work := newStatusService(t, "work", users, metadata)
	archive := newStatusService(t, "archive", users, metadata)
	first, err := work.Status(ctx, owner, meetingID)
	if err != nil || first.MeetingID != meetingID {
		t.Fatalf("первое чтение: %+v, ошибка %v", first, err)
	}
	for _, tc := range []struct {
		name    string
		service *meetings.Service
		owner   meetings.Identity
		id      int64
	}{
		{"other_owner", work, other, meetingID},
		{"missing_meeting", work, owner, meetingID + 1},
		{"other_namespace", archive, owner, meetingID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.service.Status(ctx, tc.owner, tc.id)
			if got != (meetings.MeetingStatus{}) || !errors.Is(err, storage.ErrMeetingNotFound) {
				t.Fatalf("ожидалась недоступная встреча, получено %+v, ошибка %v", got, err)
			}
		})
	}
	again, err := work.Status(ctx, owner, meetingID)
	if err != nil || again != first {
		t.Fatalf("повторное чтение: %+v, ошибка %v; при первом чтении %+v", again, err, first)
	}
	if reads != 5 {
		t.Fatalf("ожидалось пять запросов метаданных, получено %d", reads)
	}
}

func TestServiceStatusRequiresOwnerAndConfiguration(t *testing.T) {
	owner := meetings.Identity{Source: "cli", ExternalID: "42"}
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	profileErr := errors.New("ошибка профиля")
	for _, tc := range []struct {
		name       string
		ctx        context.Context
		owner      meetings.Identity
		configured bool
		wantErr    error
		wantLookup bool
	}{
		{"profile_only_service", ctx, owner, false, nil, false},
		{"invalid_owner", ctx, meetings.Identity{}, true, meetings.ErrInvalidIdentity, false},
		{"canceled", canceled, owner, true, context.Canceled, false},
		{"profile_error", ctx, owner, true, profileErr, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookedUp := false
			users := userStoreFunc(func(context.Context, meetings.Identity) (meetings.User, error) {
				lookedUp = true
				return meetings.User{}, profileErr
			})
			service := meetings.NewService(users)
			if tc.configured {
				service = newStatusService(t, "work", users, statusMetadata{})
			}
			got, err := service.Status(tc.ctx, tc.owner, 41)
			if got != (meetings.MeetingStatus{}) || err == nil || (tc.wantErr != nil && !errors.Is(err, tc.wantErr)) {
				t.Fatalf("получено %+v, ошибка %v; ожидалась ошибка %v", got, err, tc.wantErr)
			}
			if lookedUp != tc.wantLookup {
				t.Fatalf("запрос профиля: %t, ожидалось %t", lookedUp, tc.wantLookup)
			}
		})
	}
}
