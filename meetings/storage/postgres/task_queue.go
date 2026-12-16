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

// FailInterruptedTasks вызывается при старте единственного экземпляра до запуска воркеров.
func (s *MetadataStore) FailInterruptedTasks(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("PostgreSQL connection pool is not configured")
	}
	const query = `UPDATE processing_tasks
		SET state = 'failed', error_message = $1
		WHERE state = 'processing'`
	_, err := s.db.ExecContext(ctx, query, "Обработка прервана")
	return err
}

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

// Retry возвращает в очередь только ту попытку, сбой которой видел вызывающий код.
func (s *MetadataStore) Retry(ctx context.Context, task worker.Task) error {
	if s == nil || s.db == nil {
		return errors.New("PostgreSQL connection pool is not configured")
	}
	const query = `UPDATE processing_tasks
		SET state = 'created', error_message = NULL
		WHERE id = $1 AND meeting_id = $2 AND operation = $3
			AND attempt = $4 AND state = 'failed'`
	return checkTaskUpdate(s.db.ExecContext(ctx, query, task.ID, task.MeetingID, task.Operation, task.Attempt))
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
		SELECT id FROM processing_tasks
		WHERE state = $1
		ORDER BY created_at, id
		LIMIT 1
		FOR UPDATE SKIP LOCKED
	)
	UPDATE processing_tasks AS t
	SET state = $2, attempt = t.attempt + 1
	FROM candidate
	WHERE t.id = candidate.id
	RETURNING t.id, t.meeting_id, t.operation, t.attempt`

	var task worker.Task
	err = tx.QueryRowContext(ctx, query, meetings.StateCreated, meetings.StateProcessing).
		Scan(&task.ID, &task.MeetingID, &task.Operation, &task.Attempt)
	if errors.Is(err, sql.ErrNoRows) {
		return worker.Task{}, false, nil
	}
	if err != nil {
		return worker.Task{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return worker.Task{}, false, err
	}
	return task, true, nil
}

// CompleteTask сохраняет ключ результата и статус готовности одним обновлением.
func (s *MetadataStore) CompleteTask(ctx context.Context, task worker.Task, key storage.FileKey) error {
	var state meetings.MeetingState
	switch task.Operation {
	case worker.OperationTranscribe:
		state = meetings.StateTranscribed
	case worker.OperationSummarize:
		state = meetings.StateSummarized
	default:
		return worker.ErrInvalidOperation
	}
	return s.finishTask(ctx, task, state, key[:], "")
}

// FailTask сохраняет причину ошибки текущей попытки.
func (s *MetadataStore) FailTask(ctx context.Context, task worker.Task, reason string) error {
	return s.finishTask(ctx, task, meetings.StateFailed, nil, reason)
}

func (s *MetadataStore) finishTask(ctx context.Context, task worker.Task, state meetings.MeetingState, key []byte, reason string) error {
	if s == nil || s.db == nil {
		return errors.New("PostgreSQL connection pool is not configured")
	}
	if task.Attempt < 1 {
		return worker.ErrTaskNotActive
	}
	// После повтора меняется номер попытки, а после успешного коммита — состояние.
	const query = `UPDATE processing_tasks
		SET state = $5, result_key = $6, error_message = NULLIF($7, '')
		WHERE id = $1 AND meeting_id = $2 AND operation = $3
			AND attempt = $4 AND state = 'processing'`
	return checkTaskUpdate(s.db.ExecContext(ctx, query, task.ID, task.MeetingID, task.Operation, task.Attempt, state, key, reason))
}

func checkTaskUpdate(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return worker.ErrTaskNotActive
	}
	return nil
}
