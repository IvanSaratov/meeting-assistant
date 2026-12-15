package meetings

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

// TaskError содержит причину сбоя, которую можно показать в статусе встречи.
type TaskError string

func (e TaskError) Error() string { return string(e) }

// TaskProcessor читает оригинал или расшифровку с начала.
type TaskProcessor func(ctx context.Context, input io.Reader) (string, error)

// HandleTask сохраняет текст или причину сбоя. Ошибки сохранения возвращает пулу.
func (s *RecordingService) HandleTask(ctx context.Context, task worker.Task) error {
	record, current, err := s.lookupOperation(ctx, task.MeetingID, task.Operation)
	if err != nil {
		return err
	}
	if current.TaskID != task.ID || current.Attempt != task.Attempt || MeetingState(current.State) != StateProcessing {
		return nil
	}
	// Для сохранения ошибки после таймаута нужен исходный контекст воркера.
	processCtx := ctx
	if task.Operation == worker.OperationTranscribe && s.config.SpeechTimeout > 0 {
		var cancel context.CancelFunc
		processCtx, cancel = context.WithTimeout(ctx, s.config.SpeechTimeout)
		defer cancel()
	}
	text, processErr := s.processInput(processCtx, record, task.Operation)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := processCtx.Err(); err != nil {
		processErr = err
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

func (s *RecordingService) taskInput(record storage.StatusRecord, op worker.Operation) (storage.FileKey, TaskProcessor, error) {
	switch op {
	case worker.OperationTranscribe:
		if s.config.Speech == nil {
			return storage.FileKey{}, nil, ErrProviderDisabled
		}
		return record.OriginalKey, s.config.Speech.Transcribe, nil
	case worker.OperationSummarize:
		if MeetingState(record.Transcription.State) != StateTranscribed {
			return storage.FileKey{}, nil, ErrTranscriptionNotReady
		}
		if s.config.Summarize == nil {
			return storage.FileKey{}, nil, ErrProviderDisabled
		}
		return record.Transcription.ResultKey, s.config.Summarize, nil
	default:
		return storage.FileKey{}, nil, worker.ErrInvalidOperation
	}
}

func (s *RecordingService) processInput(ctx context.Context, record storage.StatusRecord, op worker.Operation) (string, error) {
	key, process, err := s.taskInput(record, op)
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
	return process(ctx, recordingReader{ctx, input})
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
	if errors.Is(err, ErrProviderDisabled) {
		return "Провайдер обработки отключён"
	}
	if errors.Is(err, speech.ErrInvalidAudio) {
		return "Формат аудио не поддерживается или файл повреждён"
	}
	if errors.Is(err, speech.ErrUnavailable) {
		return "Распознавание речи недоступно"
	}
	if errors.Is(err, speech.ErrNoSpeech) {
		return "В записи не удалось распознать речь"
	}
	if operation == worker.OperationSummarize {
		return "Не удалось составить выжимку"
	}
	return "Не удалось выполнить расшифровку"
}
