package users

import (
	"context"
	"errors"
	"time"
)

var ErrInvalidIdentity = errors.New("некорректный идентификатор пользователя")

// Identity содержит внешний ID, который уже проверило приложение.
type Identity struct {
	Source     string
	ExternalID string
}

type User struct {
	ID        int64
	Identity  Identity
	CreatedAt time.Time
}

type UserStore interface {
	// Одновременные запросы с одним источником и внешним ID должны вернуть один профиль.
	GetOrCreateUser(ctx context.Context, identity Identity) (User, error)
}
