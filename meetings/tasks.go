package meetings

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

// TaskError содержит причину сбоя, которую можно показать в статусе встречи.
type TaskError string

func (e TaskError) Error() string { return string(e) }

// TaskProcessor читает оригинал или расшифровку с начала.
type TaskProcessor func(ctx context.Context, task worker.Task, input io.Reader) (string, error)

// TaskHandler сохраняет текст или причину сбоя. Ошибки сохранения возвращает пулу.
func (s *RecordingService) TaskHandler(process TaskProcessor) func(context.Context, worker.Task) error {
	if process == nil {
		return nil
	}
	return func(ctx context.Context, task worker.Task) error {
		record, current, err := s.lookupOperation(ctx, task.MeetingID, task.Operation)
		if err != nil {
			return err
		}
		if current.TaskID != task.ID || current.Attempt != task.Attempt || MeetingState(current.State) != StateProcessing {
			return nil
		}
		text, processErr := s.processInput(ctx, record, task, process)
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
		err = s.CompleteTask(ctx, task, text)
		if errors.Is(err, worker.ErrTaskNotActive) {
			return nil
		}
		return err
	}
}

func (s *RecordingService) processInput(ctx context.Context, record storage.StatusRecord, task worker.Task, process TaskProcessor) (string, error) {
	key, err := inputKey(record, task.Operation)
	if err != nil {
		return "", err
	}
	input, err := s.config.Files.Open(ctx, key)
	if err != nil {
		return "", TaskError("Не удалось открыть исходные данные для обработки")
	}
	// Освобождаем соединение с хранилищем до записи результата или ошибки.
	defer input.Close()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return process(ctx, task, recordingReader{ctx, input})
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
