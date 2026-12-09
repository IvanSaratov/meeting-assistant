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
	// StateTranscribed означает, что расшифровка сохранена и доступна владельцу.
	StateTranscribed TaskState = "transcribed"
	// StateSummarized означает, что краткая выжимка сохранена и доступна владельцу.
	StateSummarized TaskState = "summarized"
	// StateCompleted означает, что все этапы обработки успешно завершены.
	StateCompleted TaskState = "completed"
	// StateFailed означает, что обработка завершилась ошибкой. Уже сохранённые результаты доступны владельцу.
	StateFailed TaskState = "failed"
)

// MeetingStatus — текущий статус обработки встречи для её владельца.
type MeetingStatus struct {
	MeetingID int64
	State     TaskState
	CreatedAt time.Time
	// StateChangedAt при создании равно CreatedAt и обновляется при смене состояния.
	// Нулевое значение означает, что время перехода старой задачи неизвестно.
	StateChangedAt time.Time
	// ErrorMessage содержит понятную владельцу причину сбоя при StateFailed, иначе пусто.
	ErrorMessage string
}

// Status возвращает текущий статус встречи владельца в активном наборе данных.
// При первом обращении создаётся профиль. Для чужого или отсутствующего ID
// метод возвращает storage.ErrMeetingNotFound.
func (s *Service) Status(ctx context.Context, owner Identity, meetingID int64) (MeetingStatus, error) {
	if s.recordings == nil {
		return MeetingStatus{}, errRecordingsNotConfigured
	}
	user, err := s.GetOrCreateUser(ctx, owner)
	if err != nil {
		return MeetingStatus{}, err
	}
	record, err := s.recordings.Metadata.Status(ctx, s.recordings.Namespace, user.ID, meetingID)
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
