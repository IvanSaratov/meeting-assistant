package postgres

import (
	"context"
	"database/sql"
	"errors"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

// MetadataStore хранит встречи и задачи обработки в PostgreSQL.
type MetadataStore struct{ db *sql.DB }

var _ storage.MetadataStore = (*MetadataStore)(nil)

func NewMetadataStore(db *sql.DB) *MetadataStore { return &MetadataStore{db: db} }

// Register создаёт встречу и задачу в одной транзакции.
func (s *MetadataStore) Register(ctx context.Context, r storage.RecordingRegistration) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errors.New("PostgreSQL connection pool is not configured")
	}

	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	const insert = `INSERT INTO meetings (original_key, sha256, size_bytes)
		VALUES ($1, $2, $3)
		ON CONFLICT (original_key) DO NOTHING RETURNING id`
	var id int64
	err = tx.QueryRowContext(ctx, insert, r.Key[:], r.SHA256[:], r.Size).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// Отдельный запрос видит встречу, которую успела создать другая транзакция.
		var matches bool
		const find = `SELECT id, sha256 = $2 AND size_bytes = $3
			FROM meetings WHERE original_key = $1`
		err = tx.QueryRowContext(ctx, find, r.Key[:], r.SHA256[:], r.Size).Scan(&id, &matches)
		if err == nil && !matches {
			return 0, storage.ErrFileConflict
		}
	case err == nil:
		_, err = tx.ExecContext(ctx, "INSERT INTO processing_tasks (meeting_id, state) VALUES ($1, $2)", id, meetings.StateCreated)
	}
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

// FileKey возвращает ключ оригинала по ID встречи.
func (s *MetadataStore) FileKey(ctx context.Context, meetingID int64) (storage.FileKey, error) {
	var key storage.FileKey
	if s == nil || s.db == nil {
		return key, errors.New("PostgreSQL connection pool is not configured")
	}
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT original_key FROM meetings WHERE id = $1`, meetingID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return key, storage.ErrFileNotFound
	}
	if err != nil {
		return key, err
	}
	return decodeFileKey(raw)
}

// Status возвращает состояние обработки встречи по её ID.
func (s *MetadataStore) Status(ctx context.Context, meetingID int64) (storage.StatusRecord, error) {
	if s == nil || s.db == nil {
		return storage.StatusRecord{}, errors.New("PostgreSQL connection pool is not configured")
	}
	const query = `SELECT m.id, t.state, m.created_at, t.state_changed_at, t.error_message
		FROM meetings AS m
		LEFT JOIN processing_tasks AS t ON t.meeting_id = m.id
		WHERE m.id = $1`
	var record storage.StatusRecord
	var taskState sql.NullString
	var changedAt sql.NullTime
	var message sql.NullString
	err := s.db.QueryRowContext(ctx, query, meetingID).
		Scan(&record.MeetingID, &taskState, &record.CreatedAt, &changedAt, &message)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.StatusRecord{}, storage.ErrMeetingNotFound
	}
	if err != nil {
		return storage.StatusRecord{}, err
	}
	if !taskState.Valid {
		record.State = string(meetings.StateUploaded)
		record.StateChangedAt = record.CreatedAt
		return record, nil
	}
	record.State = taskState.String
	record.StateChangedAt = changedAt.Time
	if record.State == string(meetings.StateFailed) {
		record.ErrorMessage = message.String
		if record.ErrorMessage == "" {
			record.ErrorMessage = "no failure reason was recorded"
		}
	}
	return record, nil
}

func decodeFileKey(raw []byte) (storage.FileKey, error) {
	var key storage.FileKey
	if len(raw) != len(key) {
		return key, errors.New("invalid original recording key length in PostgreSQL")
	}
	copy(key[:], raw)
	return key, nil
}
