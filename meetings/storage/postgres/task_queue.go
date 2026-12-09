package postgres

import (
	"context"
	"database/sql"
	"errors"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

var _ worker.TaskQueue = (*MetadataStore)(nil)

// Claim выдаёт самую старую доступную задачу набора данных.
// Задачи, заблокированные другим обработчиком, пропускаются.
func (s *MetadataStore) Claim(ctx context.Context, namespace string) (worker.Task, bool, error) {
	if s == nil || s.db == nil {
		return worker.Task{}, false, errors.New("не задан пул соединений PostgreSQL")
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return worker.Task{}, false, err
	}
	defer tx.Rollback()

	const query = `WITH candidate AS (
		SELECT t.meeting_id, m.original_key
		FROM processing_tasks AS t
		JOIN meetings AS m ON m.id = t.meeting_id
		WHERE m.namespace = $1 AND t.state = $2
		ORDER BY t.created_at, t.meeting_id
		LIMIT 1
		FOR UPDATE OF t SKIP LOCKED
	)
	UPDATE processing_tasks AS t
	SET state = $3
	FROM candidate
	WHERE t.meeting_id = candidate.meeting_id
	RETURNING t.meeting_id, candidate.original_key`

	var task worker.Task
	var rawKey []byte
	err = tx.QueryRowContext(ctx, query, namespace, meetings.StateCreated, meetings.StateProcessing).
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
