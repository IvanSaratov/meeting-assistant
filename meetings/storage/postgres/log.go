package postgres

import (
	"context"
	"errors"
	"log/slog"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
	"github.com/lib/pq"
)

// Ошибка драйвера может содержать значения полей и параметры соединения.
func databaseError(action string, err error, fields ...any) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, storage.ErrMeetingNotFound) || errors.Is(err, worker.ErrTaskNotActive) {
		return err
	}
	log := slog.With("action", action)
	var dbErr *pq.Error
	if errors.As(err, &dbErr) {
		log = log.With("sqlstate", dbErr.Code)
	}
	log.Error("database operation failed", fields...)
	if databaseUnavailable(err) {
		return errors.Join(storage.ErrDatabaseUnavailable, err)
	}
	return err
}

func taskChange(task worker.Task, state meetings.MeetingState, action string, err error) error {
	fields := []any{"meeting_id", task.MeetingID, "task_id", task.ID, "operation", task.Operation, "attempt", task.Attempt}
	if err != nil {
		return databaseError(action, err, fields...)
	}
	slog.With(fields...).Info("task state changed", "action", action, "state", state)
	return nil
}
