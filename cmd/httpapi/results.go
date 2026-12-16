package main

import (
	"errors"
	"io"
	"net/http"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

func (h handlers) result(op worker.Operation) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := meetingID(w, r)
		if !ok {
			return
		}
		text, err := h.recordings.ReadResult(r.Context(), id, op)
		if err != nil {
			writeMeetingError(w, err)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if _, err := io.WriteString(w, text); err != nil {
			panic(http.ErrAbortHandler)
		}
	}
}

func writeMeetingError(w http.ResponseWriter, err error) {
	status, code := http.StatusInternalServerError, "internal_error"
	switch {
	case errors.Is(err, storage.ErrMeetingNotFound):
		status, code = http.StatusNotFound, "meeting_not_found"
	case errors.Is(err, meetings.ErrResultNotReady):
		status, code = http.StatusConflict, "result_not_ready"
	case errors.Is(err, worker.ErrTaskFailed):
		status, code = http.StatusConflict, "task_failed"
	case errors.Is(err, meetings.ErrTranscriptionNotReady):
		status, code = http.StatusConflict, "transcription_not_ready"
	case errors.Is(err, meetings.ErrTaskNotStarted):
		status, code = http.StatusConflict, "task_not_started"
	case errors.Is(err, meetings.ErrProviderDisabled):
		status, code = http.StatusServiceUnavailable, "provider_disabled"
	case errors.Is(err, storage.ErrFileNotFound):
		code = "file_unavailable"
	}
	writeJSON(w, status, map[string]string{"error": code})
}
