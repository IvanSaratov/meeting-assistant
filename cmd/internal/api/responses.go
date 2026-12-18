// Package api описывает JSON-ответы сервера, которые читает CLI.
package api

import "time"

type Meeting struct {
	ID int64 `json:"meeting_id"`
	Operation
	CreatedAt     time.Time `json:"created_at"`
	Transcription Operation `json:"transcription"`
	Summary       Operation `json:"summary"`
	Description   string    `json:"description,omitempty"`
}

type Operation struct {
	TaskID    int64      `json:"task_id,omitempty"`
	State     string     `json:"state"`
	ChangedAt *time.Time `json:"state_changed_at"`
	Message   string     `json:"error_message,omitempty"`
}

type Upload struct {
	ID int64 `json:"meeting_id"`
}

type Task struct {
	TaskID int64 `json:"task_id"`
}

type TextResult struct {
	Text string `json:"text"`
}

type Error struct {
	Code string `json:"error"`
}
