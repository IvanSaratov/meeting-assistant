package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

var _ worker.TaskQueue = (*MetadataStore)(nil)

// Enqueue ставит операцию в очередь для существующей встречи.
func (s *MetadataStore) Enqueue(ctx context.Context, meetingID int64, operation worker.Operation) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errors.New("PostgreSQL connection pool is not configured")
	}
	if operation != worker.OperationTranscribe && operation != worker.OperationSummarize {
		return 0, worker.ErrInvalidOperation
	}
	const insert = `INSERT INTO processing_tasks (meeting_id, operation, state)
		SELECT id, $2, $3 FROM meetings WHERE id = $1
		ON CONFLICT (meeting_id, operation) DO NOTHING
		RETURNING id`
	var id int64
	err := s.db.QueryRowContext(ctx, insert, meetingID, operation, meetings.StateCreated).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}

	// Отдельный запрос видит задачу, которую параллельная транзакция успела создать.
	const find = `SELECT id, state FROM processing_tasks
		WHERE meeting_id = $1 AND operation = $2`
	var state meetings.MeetingState
	err = s.db.QueryRowContext(ctx, find, meetingID, operation).Scan(&id, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, storage.ErrMeetingNotFound
	}
	if err != nil {
		return 0, err
	}
	switch state {
	case meetings.StateCreated, meetings.StateProcessing:
		return id, nil
	case meetings.StateTranscribed, meetings.StateSummarized:
		return 0, worker.ErrTaskCompleted
	case meetings.StateFailed:
		return 0, worker.ErrTaskFailed
	default:
		return 0, fmt.Errorf("unexpected task state %q", state)
	}
}

// Claim берёт старейшую задачу, пропуская задачи, занятые другими воркерами.
func (s *MetadataStore) Claim(ctx context.Context) (worker.Task, bool, error) {
	if s == nil || s.db == nil {
		return worker.Task{}, false, errors.New("PostgreSQL connection pool is not configured")
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return worker.Task{}, false, err
	}
	defer tx.Rollback()

	const query = `WITH candidate AS (
		SELECT t.id, m.original_key
		FROM processing_tasks AS t
		JOIN meetings AS m ON m.id = t.meeting_id
		WHERE t.state = $1
		ORDER BY t.created_at, t.id
		LIMIT 1
		FOR UPDATE OF t SKIP LOCKED
	)
	UPDATE processing_tasks AS t
	SET state = $2
	FROM candidate
	WHERE t.id = candidate.id
	RETURNING t.meeting_id, candidate.original_key`

	var task worker.Task
	var rawKey []byte
	err = tx.QueryRowContext(ctx, query, meetings.StateCreated, meetings.StateProcessing).
		Scan(&task.MeetingID, &rawKey)
	if errors.Is(err, sql.ErrNoRows) {
		return worker.Task{}, false, nil
	}
	if err != nil {
		return worker.Task{}, false, err
	}
	task.FileKey, err = decodeFileKey(rawKey)
	if err != nil {
		return worker.Task{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return worker.Task{}, false, err
	}
	return task, true, nil
}
