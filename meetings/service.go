package meetings

import (
	"context"

	"github.com/IvanSaratov/meeting-assistant/meetings/internal/users"
)

// Identity — внешний ID пользователя и система, которая его выдала.
type Identity = users.Identity

// User — профиль пользователя в сервисе.
type User = users.User

// UserStore хранит профили по источнику и внешнему ID.
type UserStore = users.UserStore

// ErrInvalidIdentity означает, что не указан источник или внешний ID.
var ErrInvalidIdentity = users.ErrInvalidIdentity

// Service управляет встречами и профилями пользователей.
type Service struct {
	users      UserStore
	recordings *RecordingConfig
}

// NewService создаёт сервис с хранилищем пользователей.
func NewService(users UserStore) *Service {
	return &Service{users: users}
}

// GetOrCreateUser находит профиль или создаёт его при первом обращении.
func (s *Service) GetOrCreateUser(ctx context.Context, identity Identity) (User, error) {
	return users.GetOrCreateUser(ctx, s.users, identity)
}
