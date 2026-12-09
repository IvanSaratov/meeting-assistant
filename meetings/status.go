package meetings

import "time"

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
