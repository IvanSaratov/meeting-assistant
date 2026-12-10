package postgres

import (
	"context"
	"database/sql"
	"errors"

	"github.com/IvanSaratov/meeting-assistant/meetings"
)

// UserStore хранит профили пользователей в PostgreSQL.
type UserStore struct {
	db *sql.DB
}

// NewUserStore использует уже открытый пул соединений.
func NewUserStore(db *sql.DB) *UserStore {
	return &UserStore{db: db}
}

// GetOrCreateUser находит профиль или создаёт его при первом обращении.
func (s *UserStore) GetOrCreateUser(ctx context.Context, identity meetings.Identity) (meetings.User, error) {
	if s == nil || s.db == nil {
		return meetings.User{}, errors.New("PostgreSQL connection pool is not configured")
	}
	const insert = `INSERT INTO users (source, external_id) VALUES ($1, $2)
		ON CONFLICT (source, external_id) DO NOTHING
		RETURNING id, source, external_id, created_at`
	user, err := s.queryUser(ctx, insert, identity)
	if !errors.Is(err, sql.ErrNoRows) {
		return user, err
	}

	// Отдельный запрос увидит профиль, даже если его только что создал другой клиент.
	const find = `SELECT id, source, external_id, created_at FROM users
		WHERE source = $1 AND external_id = $2`
	return s.queryUser(ctx, find, identity)
}

func (s *UserStore) queryUser(ctx context.Context, query string, identity meetings.Identity) (meetings.User, error) {
	var user meetings.User
	row := s.db.QueryRowContext(ctx, query, identity.Source, identity.ExternalID)
	if err := row.Scan(&user.ID, &user.Identity.Source, &user.Identity.ExternalID, &user.CreatedAt); err != nil {
		return meetings.User{}, err
	}
	return user, nil
}
