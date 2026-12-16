package meetings

import (
	"context"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

// MeetingState — состояние встречи или отдельной операции.
type MeetingState string

const (
	// StateNotStarted означает, что задачу для этой операции ещё не создали.
	StateNotStarted MeetingState = "not_started"
	// StateUploaded означает, что запись загружена и задачи обработки ещё нет.
	StateUploaded MeetingState = "uploaded"
	// StateCreated означает, что задача ожидает обработки.
	StateCreated MeetingState = "created"
	// StateProcessing означает, что обработчик приступил к задаче.
	StateProcessing MeetingState = "processing"
	// StateTranscribed означает, что расшифровка сохранена.
	StateTranscribed MeetingState = "transcribed"
	// StateSummarized означает, что краткая выжимка сохранена.
	StateSummarized MeetingState = "summarized"
	// StateCompleted означает, что готовы и расшифровка, и выжимка.
	StateCompleted MeetingState = "completed"
	// StateFailed означает, что обработка завершилась ошибкой.
	StateFailed MeetingState = "failed"
)

// OperationStatus описывает текущую задачу расшифровки или выжимки.
type OperationStatus struct {
	TaskID int64
	State  MeetingState
	// У старых задач дата перехода может быть неизвестна.
	StateChangedAt time.Time
	ErrorMessage   string
}

// MeetingStatus описывает состояние обработки встречи.
type MeetingStatus struct {
	MeetingID int64
	State     MeetingState
	CreatedAt time.Time
	// Последнее известное изменение задач, а до их создания — время загрузки.
	StateChangedAt time.Time
	// Причина последней ошибки среди задач в состоянии failed.
	ErrorMessage  string
	Transcription OperationStatus
	Summary       OperationStatus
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
