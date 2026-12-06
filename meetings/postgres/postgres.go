// Пакет postgres подключает библиотеку к PostgreSQL.
//
// Deprecated: используйте github.com/IvanSaratov/meeting-assistant/meetings/storage/postgres.
package postgres

import (
	"context"
	"database/sql"

	postgresstore "github.com/IvanSaratov/meeting-assistant/meetings/storage/postgres"
)

type UserStore = postgresstore.UserStore
type RecordingRegistry = postgresstore.RecordingRegistry
type OriginalStore = postgresstore.OriginalStore

func Open(ctx context.Context, dsn string) (*sql.DB, error) {
	return postgresstore.Open(ctx, dsn)
}

func NewUserStore(db *sql.DB) *UserStore {
	return postgresstore.NewUserStore(db)
}

func NewRecordingRegistry(db *sql.DB) *RecordingRegistry {
	return postgresstore.NewRecordingRegistry(db)
}

func NewOriginalStore(db *sql.DB) *OriginalStore {
	return postgresstore.NewOriginalStore(db)
}
