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

var (
	ErrProviderDisabled      = errors.New("provider is disabled")
	ErrTaskNotStarted        = errors.New("task has not been started")
	ErrTranscriptionNotReady = errors.New("transcription is not ready")
)

// StartResult содержит ID активной задачи или готовый текст при TaskID == 0.
type StartResult struct {
	TaskID int64
	Text   string
}

// Start ставит операцию в очередь, только если задачи ещё нет.
func (s *RecordingService) Start(ctx context.Context, meetingID int64, op worker.Operation) (StartResult, error) {
	record, task, err := s.lookupOperation(ctx, meetingID, op)
	if err != nil {
		return StartResult{}, err
	}
	if task.State != "" {
		return s.taskResult(ctx, task)
	}
	if err := s.checkInput(ctx, record, op); err != nil {
		return StartResult{}, err
	}
	id, err := s.config.Queue.Enqueue(ctx, meetingID, op)
	if err != nil {
		return s.resolveQueueError(ctx, meetingID, op, err)
	}
	return StartResult{TaskID: id}, nil
}

// Retry возвращает в очередь только задачу с неудачной попыткой.
func (s *RecordingService) Retry(ctx context.Context, meetingID int64, op worker.Operation) (StartResult, error) {
	record, task, err := s.lookupOperation(ctx, meetingID, op)
	if err != nil {
		return StartResult{}, err
	}
	if MeetingState(task.State) != StateFailed {
		return s.taskResult(ctx, task)
	}
	if err := s.checkInput(ctx, record, op); err != nil {
		return StartResult{}, err
	}
	err = s.config.Queue.Retry(ctx, worker.Task{
		ID: task.TaskID, MeetingID: meetingID, Operation: op, Attempt: task.Attempt,
	})
	if err != nil {
		return s.resolveQueueError(ctx, meetingID, op, err)
	}
	return StartResult{TaskID: task.TaskID}, nil
}

func (s *RecordingService) lookupOperation(
	ctx context.Context, meetingID int64, op worker.Operation,
) (storage.StatusRecord, storage.OperationRecord, error) {
	if err := ctx.Err(); err != nil {
		return storage.StatusRecord{}, storage.OperationRecord{}, err
	}
	if op != worker.OperationTranscribe && op != worker.OperationSummarize {
		return storage.StatusRecord{}, storage.OperationRecord{}, worker.ErrInvalidOperation
	}
	record, err := s.config.Metadata.Status(ctx, meetingID)
	if op == worker.OperationTranscribe {
		return record, record.Transcription, err
	}
	return record, record.Summary, err
}

func (s *RecordingService) checkInput(ctx context.Context, record storage.StatusRecord, op worker.Operation) error {
	input, err := inputKey(record, op)
	if err != nil {
		return err
	}
	if op == worker.OperationTranscribe && !s.config.SpeechEnabled ||
		op == worker.OperationSummarize && !s.config.LLMEnabled {
		return ErrProviderDisabled
	}
	return s.config.Files.Check(ctx, input)
}

func (s *RecordingService) resolveQueueError(ctx context.Context, meetingID int64, op worker.Operation, cause error) (StartResult, error) {
	if !errors.Is(cause, worker.ErrTaskCompleted) && !errors.Is(cause, worker.ErrTaskNotActive) {
		return StartResult{}, cause
	}
	// Другой запрос уже изменил задачу. Даже при новом сбое повторно её не ставим.
	_, task, err := s.lookupOperation(ctx, meetingID, op)
	if err != nil {
		return StartResult{}, err
	}
	return s.taskResult(ctx, task)
}

func (s *RecordingService) taskResult(ctx context.Context, task storage.OperationRecord) (StartResult, error) {
	switch MeetingState(task.State) {
	case "":
		return StartResult{}, ErrTaskNotStarted
	case StateCreated, StateProcessing:
		return StartResult{TaskID: task.TaskID}, nil
	case StateFailed:
		return StartResult{}, worker.ErrTaskFailed
	case StateTranscribed, StateSummarized:
		text, err := s.readText(ctx, task.ResultKey)
		return StartResult{Text: text}, err
	default:
		return StartResult{}, fmt.Errorf("unexpected task state %q", task.State)
	}
}

func inputKey(record storage.StatusRecord, op worker.Operation) (storage.FileKey, error) {
	switch op {
	case worker.OperationTranscribe:
		return record.OriginalKey, nil
	case worker.OperationSummarize:
		if MeetingState(record.Transcription.State) != StateTranscribed {
			return storage.FileKey{}, ErrTranscriptionNotReady
		}
		return record.Transcription.ResultKey, nil
	default:
		return storage.FileKey{}, worker.ErrInvalidOperation
	}
}

func (s *RecordingService) readText(ctx context.Context, key storage.FileKey) (string, error) {
	file, err := s.config.Files.Open(ctx, key)
	if err != nil {
		return "", err
	}
	defer file.Close()
	var text strings.Builder
	if _, err := io.Copy(&text, recordingReader{ctx, file}); err != nil {
		return "", err
	}
	return text.String(), nil
}
