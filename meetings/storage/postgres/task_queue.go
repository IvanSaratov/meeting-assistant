package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
)

var _ worker.TaskQueue = (*MetadataStore)(nil)

// FailInterruptedTasks переводит все задачи из processing в failed.
// Вызывайте только при остановленном пуле, когда других экземпляров сервиса нет.
func (s *MetadataStore) FailInterruptedTasks(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errNoDatabase
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return recoveryError(err)
	}
	defer tx.Rollback()

	// При потере ответа на COMMIT выдача задачи ещё может завершаться.
	// После ожидания блокировки отдельный UPDATE увидит её итог.
	if _, err := tx.ExecContext(ctx, "LOCK TABLE processing_tasks IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return recoveryError(err)
	}
	const query = `UPDATE processing_tasks
		SET state = 'failed', error_message = $1
		WHERE state = 'processing'
		RETURNING id, meeting_id, operation, attempt`
	rows, err := tx.QueryContext(ctx, query, "Обработка прервана")
	if err != nil {
		return recoveryError(err)
	}
	defer rows.Close()
	var interrupted []worker.Task
	for rows.Next() {
		var task worker.Task
		if err := rows.Scan(&task.ID, &task.MeetingID, &task.Operation, &task.Attempt); err != nil {
			return recoveryError(err)
		}
		interrupted = append(interrupted, task)
	}
	if err := rows.Err(); err != nil {
		return recoveryError(err)
	}
	if err := tx.Commit(); err != nil {
		return recoveryError(err)
	}
	for _, task := range interrupted {
		taskChange(task, meetings.StateFailed, "interrupt", nil)
	}
	return nil
}

func recoveryError(err error) error {
	// lock_timeout и statement_timeout могут сработать раньше таймаута сверки.
	if pq.As(err, pqerror.LockNotAvailable, pqerror.QueryCanceled) != nil {
		err = errors.Join(storage.ErrDatabaseUnavailable, err)
	}
	return databaseError("interrupt", err)
}

// Enqueue ставит операцию в очередь для существующей встречи.
func (s *MetadataStore) Enqueue(ctx context.Context, meetingID int64, operation worker.Operation) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errNoDatabase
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
		taskChange(worker.Task{ID: id, MeetingID: meetingID, Operation: operation}, meetings.StateCreated, "enqueue", nil)
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, databaseError("enqueue", err, "meeting_id", meetingID, "operation", operation)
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
		return 0, databaseError("find_task", err, "meeting_id", meetingID, "operation", operation)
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

// Retry возвращает задачу в очередь, если номер неудачной попытки совпал с task.Attempt.
func (s *MetadataStore) Retry(ctx context.Context, task worker.Task) error {
	if s == nil || s.db == nil {
		return errNoDatabase
	}
	const query = `UPDATE processing_tasks
		SET state = 'created', error_message = NULL
		WHERE id = $1 AND meeting_id = $2 AND operation = $3
			AND attempt = $4 AND state = 'failed'`
	err := checkTaskUpdate(s.db.ExecContext(ctx, query, task.ID, task.MeetingID, task.Operation, task.Attempt))
	return taskChange(task, meetings.StateCreated, "retry", err)
}

// Claim пропускает заблокированные задачи и выдаёт самую старую из доступных.
func (s *MetadataStore) Claim(ctx context.Context) (worker.Task, bool, error) {
	if s == nil || s.db == nil {
		return worker.Task{}, false, errNoDatabase
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return worker.Task{}, false, databaseError("claim", err)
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
		return worker.Task{}, false, databaseError("claim", err)
	}
	if err := tx.Commit(); err != nil {
		return worker.Task{}, false, databaseError("claim", err, "meeting_id", task.MeetingID, "task_id", task.ID)
	}
	taskChange(task, meetings.StateProcessing, "claim", nil)
	return task, true, nil
}

// CompleteTask сохраняет ключ результата, описание и статус одним обновлением.
func (s *MetadataStore) CompleteTask(ctx context.Context, task worker.Task, result storage.TaskResult) error {
	var state meetings.MeetingState
	switch task.Operation {
	case worker.OperationTranscribe:
		state = meetings.StateTranscribed
	case worker.OperationSummarize:
		state = meetings.StateSummarized
	default:
		return worker.ErrInvalidOperation
	}
	// PostgreSQL не принимает нулевой символ в поле text. Сам файл остаётся без изменений.
	result.Description = strings.ReplaceAll(result.Description, "\x00", "\uFFFD")
	return s.finishTask(ctx, task, state, &result, "")
}

// FailTask сохраняет причину ошибки текущей попытки.
func (s *MetadataStore) FailTask(ctx context.Context, task worker.Task, reason string) error {
	return s.finishTask(ctx, task, meetings.StateFailed, nil, reason)
}

func (s *MetadataStore) finishTask(ctx context.Context, task worker.Task, state meetings.MeetingState, result *storage.TaskResult, reason string) error {
	if s == nil || s.db == nil {
		return errNoDatabase
	}
	if task.Attempt < 1 {
		return worker.ErrTaskNotActive
	}
	var key []byte
	var description *string
	var limit *int
	if result != nil {
		key = result.Key[:]
		description = &result.Description
		limit = &result.DescriptionLimit
	}
	// Номер попытки защищает от запоздалого ответа предыдущего воркера.
	// Проверка состояния не даёт завершить одну попытку дважды.
	const query = `UPDATE processing_tasks
		SET state = $5, result_key = $6, description = $7, description_limit = $8, error_message = NULLIF($9, '')
		WHERE id = $1 AND meeting_id = $2 AND operation = $3
			AND attempt = $4 AND state = 'processing'`
	err := checkTaskUpdate(s.db.ExecContext(ctx, query, task.ID, task.MeetingID, task.Operation, task.Attempt,
		state, key, description, limit, reason))
	return taskChange(task, state, "finish", err)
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
