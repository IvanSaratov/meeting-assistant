package meetings

import (
	"context"
	"time"
)

// MeetingState — состояние встречи с момента загрузки записи.
type MeetingState string

const (
	// StateUploaded означает, что запись загружена и задачи обработки ещё нет.
	StateUploaded MeetingState = "uploaded"
	// StateCreated означает, что оригинал сохранён и задача зарегистрирована.
	StateCreated MeetingState = "created"
	// StateProcessing означает, что обработчик приступил к работе с записью.
	StateProcessing MeetingState = "processing"
	// StateTranscribed означает, что расшифровка сохранена.
	StateTranscribed MeetingState = "transcribed"
	// StateSummarized означает, что краткая выжимка сохранена.
	StateSummarized MeetingState = "summarized"
	// StateCompleted означает, что все этапы обработки успешно завершены.
	StateCompleted MeetingState = "completed"
	// StateFailed означает, что обработка завершилась ошибкой.
	StateFailed MeetingState = "failed"
)

// MeetingStatus описывает состояние обработки встречи.
type MeetingStatus struct {
	MeetingID int64
	State     MeetingState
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
		State:          MeetingState(record.State),
		CreatedAt:      record.CreatedAt,
		StateChangedAt: record.StateChangedAt,
		ErrorMessage:   record.ErrorMessage,
	}, nil
}
