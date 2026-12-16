package meetings

import (
	"context"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

// MeetingState — состояние встречи или отдельной операции.
type MeetingState string

const (
	// Сразу после загрузки у встречи статус uploaded, а у обеих операций — not_started.
	StateNotStarted MeetingState = "not_started"
	StateUploaded   MeetingState = "uploaded"

	// Задача остаётся в created, пока воркер не заберёт её из очереди.
	StateCreated    MeetingState = "created"
	StateProcessing MeetingState = "processing"

	// У каждой операции свой статус готовности. Встреча получает completed,
	// когда сохранены оба текста.
	StateTranscribed MeetingState = "transcribed"
	StateSummarized  MeetingState = "summarized"
	StateCompleted   MeetingState = "completed"

	// Ошибка любой из операций переводит всю встречу в failed.
	StateFailed MeetingState = "failed"
)

// OperationStatus описывает одну операцию. Пока её не запускали, TaskID равен нулю.
type OperationStatus struct {
	TaskID int64
	State  MeetingState
	// У старых задач дата перехода может быть неизвестна.
	StateChangedAt time.Time
	ErrorMessage   string
}

// MeetingStatus содержит общий статус встречи и подробности по каждой операции.
type MeetingStatus struct {
	MeetingID int64
	State     MeetingState
	CreatedAt time.Time
	// Последняя известная смена статуса любой из задач. Пока задач нет — время загрузки.
	StateChangedAt time.Time
	// Причина последней ошибки среди задач в состоянии failed.
	ErrorMessage  string
	Transcription OperationStatus
	Summary       OperationStatus
}

// Status возвращает состояние встречи, даже если обработку ещё не запускали.
func (s *RecordingService) Status(ctx context.Context, meetingID int64) (MeetingStatus, error) {
	if err := ctx.Err(); err != nil {
		return MeetingStatus{}, err
	}
	record, err := s.config.Metadata.Status(ctx, meetingID)
	if err != nil {
		return MeetingStatus{}, err
	}
	return meetingStatus(record), nil
}

func meetingStatus(record storage.StatusRecord) MeetingStatus {
	transcription := operationStatus(record.Transcription)
	summary := operationStatus(record.Summary)
	status := MeetingStatus{
		MeetingID: record.MeetingID, CreatedAt: record.CreatedAt,
		Transcription: transcription, Summary: summary,
	}

	latest, other := summary, transcription
	if transcription.StateChangedAt.After(summary.StateChangedAt) {
		latest, other = transcription, summary
	}
	status.StateChangedAt = latest.StateChangedAt
	switch {
	case transcription.State == StateNotStarted && summary.State == StateNotStarted:
		status.State = StateUploaded
		status.StateChangedAt = record.CreatedAt
	case latest.State == StateFailed:
		status.State, status.ErrorMessage = StateFailed, latest.ErrorMessage
	case other.State == StateFailed:
		status.State, status.ErrorMessage = StateFailed, other.ErrorMessage
	case transcription.State == StateProcessing || summary.State == StateProcessing:
		status.State = StateProcessing
	case transcription.State == StateCreated || summary.State == StateCreated:
		status.State = StateCreated
	case transcription.State == StateTranscribed && summary.State == StateSummarized:
		status.State = StateCompleted
	case summary.State != StateNotStarted:
		status.State = summary.State
	default:
		status.State = transcription.State
	}
	return status
}

func operationStatus(record storage.OperationRecord) OperationStatus {
	if record.State == "" {
		return OperationStatus{State: StateNotStarted}
	}
	status := OperationStatus{TaskID: record.TaskID, State: MeetingState(record.State), StateChangedAt: record.StateChangedAt}
	if status.State == StateFailed {
		status.ErrorMessage = record.ErrorMessage
		if status.ErrorMessage == "" {
			status.ErrorMessage = "no failure reason was recorded"
		}
	}
	return status
}
