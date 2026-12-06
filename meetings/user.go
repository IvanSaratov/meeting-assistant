package meetings

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrInvalidIdentity означает, что не указан источник или внешний ID.
var ErrInvalidIdentity = errors.New("некорректный идентификатор пользователя")

// Identity содержит внешний ID, который уже проверило приложение.
type Identity struct {
	Source     string
	ExternalID string
}

// User — профиль пользователя в сервисе.
type User struct {
	ID        int64
	Identity  Identity
	CreatedAt time.Time
}

// UserStore хранит профили по источнику и внешнему ID.
type UserStore interface {
	// Одновременные запросы с одним источником и внешним ID должны вернуть один профиль.
	GetOrCreateUser(ctx context.Context, identity Identity) (User, error)
}

// GetOrCreateUser находит профиль или создаёт его при первом обращении.
func (s *Service) GetOrCreateUser(ctx context.Context, identity Identity) (User, error) {
	if strings.TrimSpace(identity.Source) == "" {
		return User{}, fmt.Errorf("%w: пустой источник", ErrInvalidIdentity)
	}
	if strings.TrimSpace(identity.ExternalID) == "" {
		return User{}, fmt.Errorf("%w: пустой внешний ID", ErrInvalidIdentity)
	}
	if err := ctx.Err(); err != nil {
		return User{}, err
	}
	if s.users == nil {
		return User{}, errors.New("не задано хранилище пользователей")
	}
	user, err := s.users.GetOrCreateUser(ctx, identity)
	if err != nil {
		return User{}, fmt.Errorf("получить или создать пользователя: %w", err)
	}
	return user, nil
}
