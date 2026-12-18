package postgres

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

// MetadataStore хранит встречи и задачи обработки в PostgreSQL.
type MetadataStore struct{ db *sql.DB }

var _ storage.MetadataStore = (*MetadataStore)(nil)

func NewMetadataStore(db *sql.DB) *MetadataStore { return &MetadataStore{db: db} }

// Register создаёт встречу или возвращает её ID при повторной доставке.
func (s *MetadataStore) Register(ctx context.Context, r storage.RecordingRegistration) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errNoDatabase
	}

	const insert = `WITH new_meeting AS (
		INSERT INTO meetings (original_key, sha256, size_bytes)
		VALUES ($1, $2, $3)
		ON CONFLICT (original_key) DO NOTHING RETURNING id
	)
	INSERT INTO meeting_waveforms (meeting_id, state)
	SELECT id, 'pending' FROM new_meeting
	RETURNING meeting_id`
	var id int64
	err := s.db.QueryRowContext(ctx, insert, r.Key[:], r.SHA256[:], r.Size).Scan(&id)
	if err == nil {
		slog.Info("meeting registered", "meeting_id", id, "size_bytes", r.Size)
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, databaseError("register", err)
	}

	// После конфликта отдельный запрос видит встречу, созданную параллельной доставкой.
	const find = `SELECT id, sha256 = $2 AND size_bytes = $3 FROM meetings WHERE original_key = $1`
	var matches bool
	err = s.db.QueryRowContext(ctx, find, r.Key[:], r.SHA256[:], r.Size).Scan(&id, &matches)
	if err != nil {
		return 0, databaseError("find_delivery", err)
	}
	if !matches {
		return 0, storage.ErrFileConflict
	}
	return id, nil
}

// FileKey возвращает ключ оригинала по ID встречи.
func (s *MetadataStore) FileKey(ctx context.Context, meetingID int64) (storage.FileKey, error) {
	var key storage.FileKey
	if s == nil || s.db == nil {
		return key, errNoDatabase
	}
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT original_key FROM meetings WHERE id = $1`, meetingID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return key, storage.ErrFileNotFound
	}
	if err != nil {
		return key, databaseError("original", err, "meeting_id", meetingID)
	}
	return decodeFileKey(raw)
}

const statusColumns = `m.id, m.created_at, m.original_key,
			COALESCE(t.id, 0), COALESCE(t.attempt, 0), COALESCE(t.state, ''),
			t.state_changed_at, COALESCE(t.error_message, ''), t.result_key,
			COALESCE(s.id, 0), COALESCE(s.attempt, 0), COALESCE(s.state, ''),
			s.state_changed_at, COALESCE(s.error_message, ''), s.result_key`

const fromMeetings = `
		FROM meetings AS m
		LEFT JOIN processing_tasks AS t ON t.meeting_id = m.id AND t.operation = 'transcribe'
		LEFT JOIN processing_tasks AS s ON s.meeting_id = m.id AND s.operation = 'summarize'`

// Status читает встречу и обе операции в одном запросе.
func (s *MetadataStore) Status(ctx context.Context, meetingID int64) (storage.StatusRecord, error) {
	if s == nil || s.db == nil {
		return storage.StatusRecord{}, errNoDatabase
	}
	const query = "SELECT " + statusColumns + fromMeetings + " WHERE m.id = $1"
	row := s.db.QueryRowContext(ctx, query, meetingID)
	record, err := scanStatus(row, false)
	return record, databaseError("status", err, "meeting_id", meetingID)
}

// List читает встречи вместе с их задачами, начиная с последних загрузок.
func (s *MetadataStore) List(ctx context.Context) ([]storage.StatusRecord, error) {
	if s == nil || s.db == nil {
		return nil, errNoDatabase
	}
	const query = "SELECT " + statusColumns + `,
			COALESCE(s.description, t.description, ''),
			COALESCE(s.description_limit, t.description_limit, 0)` +
		fromMeetings + " ORDER BY m.created_at DESC, m.id DESC"
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, databaseError("list", err)
	}
	defer rows.Close()
	var records []storage.StatusRecord
	for rows.Next() {
		record, err := scanStatus(rows, true)
		if err != nil {
			return nil, databaseError("list", err)
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, databaseError("list", err)
	}
	return records, nil
}

func scanStatus(row interface{ Scan(...any) error }, withDescription bool) (storage.StatusRecord, error) {
	var record storage.StatusRecord
	var original, transcript, summary []byte
	var transcriptionAt, summaryAt sql.NullTime
	fields := []any{
		&record.MeetingID, &record.CreatedAt, &original,
		&record.Transcription.TaskID, &record.Transcription.Attempt, &record.Transcription.State,
		&transcriptionAt, &record.Transcription.ErrorMessage, &transcript,
		&record.Summary.TaskID, &record.Summary.Attempt, &record.Summary.State,
		&summaryAt, &record.Summary.ErrorMessage, &summary,
	}
	if withDescription {
		fields = append(fields, &record.Description, &record.DescriptionLimit)
	}
	err := row.Scan(fields...)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.StatusRecord{}, storage.ErrMeetingNotFound
	}
	if err != nil {
		return storage.StatusRecord{}, err
	}
	record.OriginalKey, err = decodeFileKey(original)
	if err != nil {
		return storage.StatusRecord{}, err
	}
	if transcript != nil {
		record.Transcription.ResultKey, err = decodeFileKey(transcript)
		if err != nil {
			return storage.StatusRecord{}, err
		}
	}
	if summary != nil {
		record.Summary.ResultKey, err = decodeFileKey(summary)
		if err != nil {
			return storage.StatusRecord{}, err
		}
	}
	record.Transcription.StateChangedAt = transcriptionAt.Time
	record.Summary.StateChangedAt = summaryAt.Time
	return record, nil
}

func decodeFileKey(raw []byte) (storage.FileKey, error) {
	var key storage.FileKey
	if len(raw) != len(key) {
		return key, errors.New("invalid file key length in PostgreSQL")
	}
	copy(key[:], raw)
	return key, nil
}
