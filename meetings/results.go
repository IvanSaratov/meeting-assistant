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
