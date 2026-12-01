package users

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// GetOrCreateUser проверяет внешний ID и его источник перед обращением к хранилищу.
func GetOrCreateUser(ctx context.Context, store UserStore, identity Identity) (User, error) {
	if strings.TrimSpace(identity.Source) == "" {
		return User{}, fmt.Errorf("%w: пустой источник", ErrInvalidIdentity)
	}
	if strings.TrimSpace(identity.ExternalID) == "" {
		return User{}, fmt.Errorf("%w: пустой внешний ID", ErrInvalidIdentity)
	}
	if err := ctx.Err(); err != nil {
		return User{}, err
	}
	if store == nil {
		return User{}, errors.New("не задано хранилище пользователей")
	}
	user, err := store.GetOrCreateUser(ctx, identity)
	if err != nil {
		return User{}, fmt.Errorf("получить или создать пользователя: %w", err)
	}
	return user, nil
}
