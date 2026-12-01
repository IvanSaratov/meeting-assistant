package meetings_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings"
)

type userStoreFunc func(context.Context, meetings.Identity) (meetings.User, error)

func (f userStoreFunc) GetOrCreateUser(ctx context.Context, identity meetings.Identity) (meetings.User, error) {
	return f(ctx, identity)
}

func TestGetOrCreateUser(t *testing.T) {
	identity := meetings.Identity{Source: "custom", ExternalID: " Acme-0042 "}
	want := meetings.User{ID: 7, Identity: identity, CreatedAt: time.Unix(1234, 0).UTC()}
	requestCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	store := userStoreFunc(func(ctx context.Context, got meetings.Identity) (meetings.User, error) {
		deadline, _ := ctx.Deadline()
		wantDeadline, _ := requestCtx.Deadline()
		if !deadline.Equal(wantDeadline) || got != identity {
			t.Fatalf("хранилище получило срок %v и идентификатор %+v", deadline, got)
		}
		return want, nil
	})

	got, err := meetings.NewService(store).GetOrCreateUser(requestCtx, identity)
	if err != nil || got != want {
		t.Fatalf("получили %+v и ошибку %v, ожидали %+v", got, err, want)
	}
}

func TestGetOrCreateUserRejectsInvalidIdentityBeforeStorage(t *testing.T) {
	for _, tc := range []struct {
		name     string
		identity meetings.Identity
	}{
		{"пустой источник", meetings.Identity{ExternalID: "42"}},
		{"пробельный источник", meetings.Identity{Source: " \t", ExternalID: "42"}},
		{"пустой внешний ID", meetings.Identity{Source: "cli"}},
		{"пробельный внешний ID", meetings.Identity{Source: "cli", ExternalID: "\t "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := userStoreFunc(func(context.Context, meetings.Identity) (meetings.User, error) {
				t.Fatal("при ошибке валидации хранилище не должно вызываться")
				return meetings.User{}, nil
			})
			service := meetings.NewService(store)
			_, err := service.GetOrCreateUser(context.Background(), tc.identity)
			if !errors.Is(err, meetings.ErrInvalidIdentity) {
				t.Fatalf("ожидали ErrInvalidIdentity, получили %v", err)
			}
		})
	}
}

func TestGetOrCreateUserPreservesStorageError(t *testing.T) {
	cause := errors.New("хранилище недоступно")
	store := userStoreFunc(func(context.Context, meetings.Identity) (meetings.User, error) {
		return meetings.User{}, cause
	})
	_, err := meetings.NewService(store).GetOrCreateUser(context.Background(), meetings.Identity{Source: "cli", ExternalID: "42"})
	if !errors.Is(err, cause) {
		t.Fatalf("ожидали исходную ошибку хранилища, получили %v", err)
	}
}

func TestGetOrCreateUserSkipsStorageOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	store := userStoreFunc(func(context.Context, meetings.Identity) (meetings.User, error) {
		t.Fatal("при отменённом запросе хранилище не должно вызываться")
		return meetings.User{}, nil
	})
	_, err := meetings.NewService(store).GetOrCreateUser(ctx, meetings.Identity{Source: "cli", ExternalID: "42"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ожидали context.Canceled, получили %v", err)
	}
}
