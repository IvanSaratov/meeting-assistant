package main

import (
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
			writeMeetingError(w, err)
		case result.TaskID != 0:
			writeJSON(w, http.StatusAccepted, map[string]int64{"task_id": result.TaskID})
		default:
			writeJSON(w, http.StatusOK, map[string]string{"text": result.Text})
		}
	}
}
