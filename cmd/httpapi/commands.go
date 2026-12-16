package main

import (
	"log/slog"
	"net/http"

	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

func (h handlers) command(op worker.Operation, retry bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := meetingID(w, r)
		if !ok {
			return
		}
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
	}
}
