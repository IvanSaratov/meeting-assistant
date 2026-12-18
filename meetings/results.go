package meetings

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

// ErrResultNotReady — операцию ещё не запускали, она в очереди или выполняется.
var ErrResultNotReady = errors.New("meeting result is not ready")

// ReadResult возвращает сохранённую расшифровку или выжимку без запуска обработки.
func (s *RecordingService) ReadResult(ctx context.Context, meetingID int64, op worker.Operation) (string, error) {
	_, task, err := s.lookupOperation(ctx, meetingID, op)
	if err != nil {
		return "", err
	}
	return s.readText(ctx, task)
}

func (s *RecordingService) readText(ctx context.Context, task storage.OperationRecord) (string, error) {
	switch MeetingState(task.State) {
	case "", StateCreated, StateProcessing:
		return "", ErrResultNotReady
	case StateFailed:
		return "", worker.ErrTaskFailed
	case StateTranscribed, StateSummarized:
	default:
		return "", fmt.Errorf("unexpected task state %q", task.State)
	}
	return s.readTextFile(ctx, task.ResultKey)
}

func (s *RecordingService) readTextFile(ctx context.Context, key storage.FileKey) (string, error) {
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

// CompleteTask публикует результат задачи после успешной записи текста.
func (s *RecordingService) CompleteTask(ctx context.Context, task worker.Task, text string) error {
	key, err := s.saveText(ctx, task, text)
	if err != nil {
		return err
	}
	limit := s.config.DescriptionLength
	description, err := descriptionLine(recordingReader{ctx, strings.NewReader(text)}, limit)
	if err != nil {
		return fmt.Errorf("prepare description for task %d: %w", task.ID, err)
	}
	result := storage.TaskResult{Key: key, Description: description, DescriptionLimit: limit}
	if err := s.config.Metadata.CompleteTask(ctx, task, result); err != nil {
		return fmt.Errorf("complete task %d: %w", task.ID, err)
	}
	return nil
}

func (s *RecordingService) saveText(ctx context.Context, task worker.Task, text string) (storage.FileKey, error) {
	if err := ctx.Err(); err != nil {
		return storage.FileKey{}, err
	}
	if task.Operation != worker.OperationTranscribe && task.Operation != worker.OperationSummarize {
		return storage.FileKey{}, worker.ErrInvalidOperation
	}
	data := []byte(text)
	digest := sha256.Sum256(data)
	// Строку вида "ID:операция:хеш" клиент может прислать как ключ доставки.
	// Поэтому для оригинала используем SHA-256, а для результата — SHA-512/256.
	key := sha512.Sum512_256(fmt.Appendf(nil, "%d:%s:%x", task.MeetingID, task.Operation, digest))
	if err := s.config.Files.Put(ctx, key, bytes.NewReader(data), int64(len(data)), digest); err != nil {
		return storage.FileKey{}, fmt.Errorf("save %s result: %w", task.Operation, err)
	}
	return key, nil
}
