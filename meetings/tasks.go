package meetings

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

// TaskError содержит причину сбоя, которую можно показать в статусе встречи.
type TaskError string

func (e TaskError) Error() string { return string(e) }

// TaskHandler сохраняет текст или причину сбоя. Ошибки сохранения возвращает пулу.
func (s *RecordingService) TaskHandler(
	process func(context.Context, worker.Task) (string, error),
) func(context.Context, worker.Task) error {
	if process == nil {
		return nil
	}
	return func(ctx context.Context, task worker.Task) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		text, processErr := process(ctx, task)
		if err := ctx.Err(); err != nil {
			return err
		}
		if processErr != nil {
			reason := failureReason(task.Operation, processErr)
			err := s.config.Metadata.FailTask(ctx, task, reason)
			if err != nil && !errors.Is(err, worker.ErrTaskNotActive) {
				return fmt.Errorf("record failure of task %d: %w", task.ID, err)
			}
			return nil
		}
		err := s.CompleteTask(ctx, task, text)
		if errors.Is(err, worker.ErrTaskNotActive) {
			return nil
		}
		return err
	}
}

func failureReason(operation worker.Operation, err error) string {
	// В технической ошибке провайдера могут быть параметры запроса и токены.
	var reason TaskError
	if errors.As(err, &reason) && strings.TrimSpace(reason.Error()) != "" {
		return reason.Error()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "Истекло время ожидания ответа"
	}
	if operation == worker.OperationSummarize {
		return "Не удалось составить выжимку"
	}
	return "Не удалось выполнить расшифровку"
}
