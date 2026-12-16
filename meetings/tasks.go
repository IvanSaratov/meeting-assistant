package meetings

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/IvanSaratov/meeting-assistant/meetings/llm"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

// TaskError содержит причину сбоя, которую можно показать в статусе встречи.
type TaskError string

func (e TaskError) Error() string { return string(e) }

// HandleTask сохраняет текст или причину сбоя. Ошибки сохранения возвращает пулу.
func (s *RecordingService) HandleTask(ctx context.Context, task worker.Task) error {
	log := slog.With("meeting_id", task.MeetingID, "task_id", task.ID, "operation", task.Operation, "attempt", task.Attempt)
	record, current, err := s.lookupOperation(ctx, task.MeetingID, task.Operation)
	if err != nil {
		log.Error("task lookup failed")
		return err
	}
	if current.TaskID != task.ID || current.Attempt != task.Attempt || MeetingState(current.State) != StateProcessing {
		return nil
	}
	timeout := s.config.SpeechTimeout
	if task.Operation == worker.OperationSummarize {
		timeout = s.config.LLMTimeout
	}
	// Для сохранения ошибки после таймаута нужен исходный контекст воркера.
	processCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	text, processErr := s.processInput(processCtx, record, task.Operation, log)
	if err := ctx.Err(); err != nil {
		return err
	}
	if errors.Is(processErr, storage.ErrDatabaseUnavailable) {
		return processErr
	}
	if err := processCtx.Err(); err != nil {
		processErr = err
	}
	if processErr != nil {
		log.Error("task processing failed", "reason", safeFailureReason(task.Operation, processErr))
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
	if err != nil {
		log.Error("task result could not be saved")
	}
	return err
}

func (s *RecordingService) taskInput(record storage.StatusRecord, op worker.Operation) (storage.FileKey, error) {
	switch op {
	case worker.OperationTranscribe:
		if s.config.Speech == nil {
			return storage.FileKey{}, ErrProviderDisabled
		}
		return record.OriginalKey, nil
	case worker.OperationSummarize:
		if MeetingState(record.Transcription.State) != StateTranscribed {
			return storage.FileKey{}, ErrTranscriptionNotReady
		}
		if s.config.LLM == nil {
			return storage.FileKey{}, ErrProviderDisabled
		}
		return record.Transcription.ResultKey, nil
	default:
		return storage.FileKey{}, worker.ErrInvalidOperation
	}
}

func (s *RecordingService) processInput(ctx context.Context, record storage.StatusRecord, op worker.Operation, log *slog.Logger) (string, error) {
	key, err := s.taskInput(record, op)
	if err != nil {
		return "", err
	}
	if op == worker.OperationSummarize {
		// Закрываем файл расшифровки до обращения к LLM.
		transcript, err := s.readTextFile(ctx, key)
		if errors.Is(err, storage.ErrDatabaseUnavailable) {
			return "", err
		}
		if err != nil || strings.TrimSpace(transcript) == "" {
			return "", TaskError("Не удалось прочитать расшифровку")
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		log.Info("provider called", "provider", "llm")
		summary, err := s.config.LLM.Summarize(ctx, transcript)
		if err == nil && strings.TrimSpace(summary) == "" {
			return "", errors.New("empty summary")
		}
		return summary, err
	}
	input, err := s.config.Files.Open(ctx, key)
	if errors.Is(err, storage.ErrDatabaseUnavailable) {
		return "", err
	}
	if err != nil {
		return "", TaskError("Не удалось открыть исходные данные для обработки")
	}
	// Освобождаем соединение с хранилищем до записи результата или ошибки.
	defer input.Close()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	log.Info("provider called", "provider", "speech")
	return s.config.Speech.Transcribe(ctx, recordingReader{ctx, input})
}

func failureReason(operation worker.Operation, err error) string {
	// В технической ошибке провайдера могут быть параметры запроса и токены.
	var reason TaskError
	if errors.As(err, &reason) && strings.TrimSpace(reason.Error()) != "" {
		return reason.Error()
	}
	return safeFailureReason(operation, err)
}

// В лог попадают только известные сообщения, без текста ответа провайдера.
func safeFailureReason(operation worker.Operation, err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "Истекло время ожидания ответа"
	case errors.Is(err, ErrProviderDisabled):
		return "Провайдер обработки отключён"
	case errors.Is(err, speech.ErrInvalidAudio):
		return "Формат аудио не поддерживается или файл повреждён"
	case errors.Is(err, speech.ErrUnavailable):
		return "Распознавание речи недоступно"
	case errors.Is(err, speech.ErrNoSpeech):
		return "В записи не удалось распознать речь"
	case operation != worker.OperationSummarize:
		return "Не удалось выполнить расшифровку"
	case errors.Is(err, llm.ErrAccessDenied):
		return "Нет доступа к языковой модели"
	case errors.Is(err, llm.ErrQuotaExceeded):
		return "Исчерпан лимит токенов языковой модели"
	case errors.Is(err, llm.ErrRateLimited):
		return "Слишком много запросов к языковой модели"
	case errors.Is(err, llm.ErrInvalidRequest):
		return "Языковая модель отклонила запрос. Проверьте длину текста и настройки модели"
	case errors.Is(err, llm.ErrUnavailable):
		return "Языковая модель недоступна"
	case errors.Is(err, llm.ErrInvalidResponse):
		return "Языковая модель вернула некорректный ответ"
	default:
		return "Не удалось составить выжимку"
	}
}
