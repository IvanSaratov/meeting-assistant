package meetings

import (
	"context"
	"time"
)

// TaskState — состояние задачи обработки встречи.
type TaskState string

const (
	// StateCreated означает, что оригинал сохранён и задача зарегистрирована.
	StateCreated TaskState = "created"
	// StateProcessing означает, что обработчик приступил к работе с записью.
	StateProcessing TaskState = "processing"
	// StateTranscribed означает, что расшифровка сохранена.
	StateTranscribed TaskState = "transcribed"
	// StateSummarized означает, что краткая выжимка сохранена.
	StateSummarized TaskState = "summarized"
	// StateCompleted означает, что все этапы обработки успешно завершены.
	StateCompleted TaskState = "completed"
	// StateFailed означает, что обработка завершилась ошибкой.
	StateFailed TaskState = "failed"
)

// MeetingStatus описывает состояние обработки встречи.
type MeetingStatus struct {
	MeetingID int64
	State     TaskState
	CreatedAt time.Time
	// StateChangedAt хранит время смены состояния. У старых задач оно может быть нулевым.
	StateChangedAt time.Time
	// ErrorMessage содержит причину сбоя при StateFailed, иначе пусто.
	ErrorMessage string
}

// Status возвращает текущий статус встречи по её ID.
func (s *RecordingService) Status(ctx context.Context, meetingID int64) (MeetingStatus, error) {
	if err := ctx.Err(); err != nil {
		return MeetingStatus{}, err
	}
	record, err := s.config.Metadata.Status(ctx, meetingID)
	if err != nil {
		return MeetingStatus{}, err
	}
	return MeetingStatus{
		MeetingID:      record.MeetingID,
		State:          TaskState(record.State),
		CreatedAt:      record.CreatedAt,
		StateChangedAt: record.StateChangedAt,
		ErrorMessage:   record.ErrorMessage,
	}, nil
}
