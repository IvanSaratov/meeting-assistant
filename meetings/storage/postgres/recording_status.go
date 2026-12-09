package postgres

import (
	"context"
	"database/sql"
	"errors"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

// Status возвращает состояние обработки встречи владельца в указанном наборе данных.
func (s *MetadataStore) Status(ctx context.Context, namespace string, ownerID, meetingID int64) (storage.StatusRecord, error) {
	if s == nil || s.db == nil {
		return storage.StatusRecord{}, errors.New("не задан пул соединений PostgreSQL")
	}
	const query = `SELECT m.id, t.state, m.created_at, t.state_changed_at, t.error_message
		FROM meetings AS m
		JOIN processing_tasks AS t ON t.meeting_id = m.id
		WHERE m.id = $1 AND m.owner_id = $2 AND m.namespace = $3`
	var record storage.StatusRecord
	var changedAt sql.NullTime
	var message sql.NullString
	err := s.db.QueryRowContext(ctx, query, meetingID, ownerID, namespace).
		Scan(&record.MeetingID, &record.State, &record.CreatedAt, &changedAt, &message)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.StatusRecord{}, storage.ErrMeetingNotFound
	}
	if err != nil {
		return storage.StatusRecord{}, err
	}
	record.StateChangedAt = changedAt.Time
	if record.State == string(meetings.StateFailed) {
		record.ErrorMessage = message.String
		if record.ErrorMessage == "" {
			record.ErrorMessage = "Причина сбоя не была сохранена"
		}
	}
	return record, nil
}
