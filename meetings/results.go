package meetings

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"fmt"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

// CompleteTask публикует результат задачи после успешной записи текста.
func (s *RecordingService) CompleteTask(ctx context.Context, task worker.Task, text string) error {
	key, err := s.saveText(ctx, task, text)
	if err != nil {
		return err
	}
	if err := s.config.Metadata.CompleteTask(ctx, task, key); err != nil {
		return fmt.Errorf("complete task %d: %w", task.ID, err)
	}
	return nil
}

// saveText сохраняет неизменяемый результат до его привязки к встрече.
func (s *RecordingService) saveText(ctx context.Context, task worker.Task, text string) (storage.FileKey, error) {
	if err := ctx.Err(); err != nil {
		return storage.FileKey{}, err
	}
	if task.Operation != worker.OperationTranscribe && task.Operation != worker.OperationSummarize {
		return storage.FileKey{}, worker.ErrInvalidOperation
	}
	data := []byte(text)
	digest := sha256.Sum256(data)
	// Для оригинала берём SHA-256 произвольного ключа доставки. Другой хеш
	// разделяет ключи, даже если строка доставки совпала с описанием результата.
	key := sha512.Sum512_256(fmt.Appendf(nil, "%d:%s:%x", task.MeetingID, task.Operation, digest))
	if err := s.config.Files.Put(ctx, key, bytes.NewReader(data), int64(len(data)), digest); err != nil {
		return storage.FileKey{}, fmt.Errorf("save %s result: %w", task.Operation, err)
	}
	return key, nil
}
