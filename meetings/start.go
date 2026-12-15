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
	ErrTranscriptionNotReady = errors.New("transcription is not ready")
)

// StartResult содержит ID активной задачи или готовый текст при TaskID == 0.
type StartResult struct {
	TaskID int64
	Text   string
}

// Start запускает операцию или возвращает существующую задачу либо её результат.
func (s *RecordingService) Start(ctx context.Context, meetingID int64, op worker.Operation) (StartResult, error) {
	if err := ctx.Err(); err != nil {
		return StartResult{}, err
	}
	var enabled bool
	switch op {
	case worker.OperationTranscribe:
		enabled = s.config.SpeechEnabled
	case worker.OperationSummarize:
		enabled = s.config.LLMEnabled
	default:
		return StartResult{}, worker.ErrInvalidOperation
	}
	task, input, err := s.operationInput(ctx, meetingID, op)
	if err != nil {
		return StartResult{}, err
	}
	if task.State == "" {
		if !enabled {
			return StartResult{}, ErrProviderDisabled
		}
		if err := s.config.Files.Check(ctx, input); err != nil {
			return StartResult{}, err
		}
		id, err := s.config.Queue.Enqueue(ctx, meetingID, op)
		if err == nil {
			return StartResult{TaskID: id}, nil
		}
		if !errors.Is(err, worker.ErrTaskCompleted) {
			return StartResult{}, err
		}
		// Между чтением статуса и постановкой другой запрос уже получил результат.
		task, _, err = s.operationInput(ctx, meetingID, op)
		if err != nil {
			return StartResult{}, err
		}
	}
	switch MeetingState(task.State) {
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

func (s *RecordingService) operationInput(ctx context.Context, meetingID int64, op worker.Operation) (storage.OperationRecord, storage.FileKey, error) {
	record, err := s.config.Metadata.Status(ctx, meetingID)
	if err != nil {
		return storage.OperationRecord{}, storage.FileKey{}, err
	}
	if op == worker.OperationTranscribe {
		return record.Transcription, record.OriginalKey, nil
	}
	if record.Summary.State == "" && MeetingState(record.Transcription.State) != StateTranscribed {
		return storage.OperationRecord{}, storage.FileKey{}, ErrTranscriptionNotReady
	}
	return record.Summary, record.Transcription.ResultKey, nil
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
