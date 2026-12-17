package main

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

func (h handlers) upload(w http.ResponseWriter, r *http.Request) {
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || strings.TrimSpace(keys[0]) == "" {
		http.Error(w, "expected one non-empty Idempotency-Key header", http.StatusBadRequest)
		return
	}

	id, err := h.recordings.AcceptRecording(r.Context(), keys[0], r.Body)
	switch {
	case err == nil:
		slog.Info("recording uploaded", "meeting_id", id)
		writeJSON(w, http.StatusOK, map[string]int64{"meeting_id": id})
	case errors.Is(err, meetings.ErrRecordingEmpty):
		http.Error(w, meetings.ErrRecordingEmpty.Error(), http.StatusBadRequest)
	case errors.Is(err, meetings.ErrRecordingTooLarge):
		http.Error(w, meetings.ErrRecordingTooLarge.Error(), http.StatusRequestEntityTooLarge)
	case errors.Is(err, storage.ErrFileConflict):
		http.Error(w, storage.ErrFileConflict.Error(), http.StatusConflict)
	case errors.Is(err, storage.ErrDatabaseUnavailable):
		writeMeetingError(w, err, "action", "upload")
	default:
		slog.Error("recording upload failed")
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
	}
}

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

func (h handlers) status(w http.ResponseWriter, r *http.Request, id int64) {
	status, err := h.recordings.Status(r.Context(), id)
	if err != nil {
		writeMeetingError(w, err, "action", "status", "meeting_id", id)
		return
	}
	writeJSON(w, http.StatusOK, statusResponse(status))
}

func (h handlers) result(op worker.Operation) http.HandlerFunc {
	return withMeetingID(func(w http.ResponseWriter, r *http.Request, id int64) {
		text, err := h.recordings.ReadResult(r.Context(), id, op)
		if err != nil {
			writeMeetingError(w, err, "action", "read_result", "meeting_id", id, "operation", op)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if _, err := io.WriteString(w, text); err != nil {
			panic(http.ErrAbortHandler)
		}
	})
}

func (h handlers) command(op worker.Operation, retry bool) http.HandlerFunc {
	return withMeetingID(func(w http.ResponseWriter, r *http.Request, id int64) {
		run := h.recordings.Start
		if retry {
			run = h.recordings.Retry
		}
		result, err := run(r.Context(), id, op)
		switch {
		case err != nil:
			writeMeetingError(w, err, "action", "command", "meeting_id", id, "operation", op, "retry", retry)
		case result.TaskID != 0:
			slog.Info("command accepted", "meeting_id", id, "operation", op, "retry", retry, "task_id", result.TaskID)
			writeJSON(w, http.StatusAccepted, map[string]int64{"task_id": result.TaskID})
		default:
			writeJSON(w, http.StatusOK, map[string]string{"text": result.Text})
		}
	})
}

func (h handlers) original(w http.ResponseWriter, r *http.Request, id int64) {
	original, err := h.recordings.OpenRecording(r.Context(), id)
	if errors.Is(err, storage.ErrDatabaseUnavailable) {
		writeMeetingError(w, err, "action", "original", "meeting_id", id)
		return
	}
	if errors.Is(err, storage.ErrFileNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		slog.Error("original could not be opened", "meeting_id", id)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	defer original.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="meeting-%d-original"`, id))
	if _, err := io.Copy(w, original); err != nil {
		// Если заголовки уже ушли, клиент узнает о неполной загрузке по обрыву ответа.
		panic(http.ErrAbortHandler)
	}
}
