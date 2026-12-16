package main

import (
	"net/http"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings"
)

type operationResponse struct {
	TaskID         int64                 `json:"task_id,omitempty"`
	State          meetings.MeetingState `json:"state"`
	StateChangedAt *time.Time            `json:"state_changed_at"`
	ErrorMessage   string                `json:"error_message,omitempty"`
}

type meetingResponse struct {
	MeetingID      int64                 `json:"meeting_id"`
	State          meetings.MeetingState `json:"state"`
	CreatedAt      time.Time             `json:"created_at"`
	StateChangedAt *time.Time            `json:"state_changed_at"`
	ErrorMessage   string                `json:"error_message,omitempty"`
	Transcription  operationResponse     `json:"transcription"`
	Summary        operationResponse     `json:"summary"`
	Description    string                `json:"description,omitempty"`
}

func changedAt(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func statusResponse(s meetings.MeetingStatus) meetingResponse {
	operation := func(op meetings.OperationStatus) operationResponse {
		return operationResponse{TaskID: op.TaskID, State: op.State, StateChangedAt: changedAt(op.StateChangedAt), ErrorMessage: op.ErrorMessage}
	}
	return meetingResponse{
		MeetingID: s.MeetingID, State: s.State, CreatedAt: s.CreatedAt,
		StateChangedAt: changedAt(s.StateChangedAt), ErrorMessage: s.ErrorMessage,
		Transcription: operation(s.Transcription), Summary: operation(s.Summary),
	}
}

func (h handlers) list(w http.ResponseWriter, r *http.Request) {
	items, err := h.recordings.List(r.Context())
	if err != nil {
		writeMeetingError(w, err, "action", "list")
		return
	}
	response := make([]meetingResponse, len(items))
	for i, item := range items {
		response[i] = statusResponse(item.MeetingStatus)
		response[i].Description = item.Description
	}
	writeJSON(w, http.StatusOK, response)
}

func (h handlers) status(w http.ResponseWriter, r *http.Request) {
	id, ok := meetingID(w, r)
	if !ok {
		return
	}
	status, err := h.recordings.Status(r.Context(), id)
	if err != nil {
		writeMeetingError(w, err, "action", "status", "meeting_id", id)
		return
	}
	writeJSON(w, http.StatusOK, statusResponse(status))
}
