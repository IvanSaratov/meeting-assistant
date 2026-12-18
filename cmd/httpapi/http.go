package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/IvanSaratov/meeting-assistant/cmd/internal/api"
	"github.com/IvanSaratov/meeting-assistant/cmd/ui"
	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/waveform"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

type handlers struct {
	pollIntervals ui.PollIntervals
	readWaveform  func(context.Context, int64) (string, waveform.Data, error)
	recordings    interface {
		AcceptRecording(context.Context, string, io.Reader) (int64, error)
		OpenRecording(context.Context, int64) (io.ReadCloser, error)
		List(context.Context) ([]meetings.MeetingListItem, error)
		Status(context.Context, int64) (meetings.MeetingStatus, error)
		ReadResult(context.Context, int64, worker.Operation) (string, error)
		Start(context.Context, int64, worker.Operation) (meetings.StartResult, error)
		Retry(context.Context, int64, worker.Operation) (meetings.StartResult, error)
	}
}

func (h handlers) routes() http.Handler {
	mux := http.NewServeMux()
	h.pollIntervals.Register(mux)
	mux.HandleFunc("GET /health", h.health)
	mux.HandleFunc("POST /meetings", h.upload)
	mux.HandleFunc("GET /meetings", h.list)
	mux.HandleFunc("GET /meetings/{id}/status", withMeetingID(h.status))
	mux.HandleFunc("GET /meetings/{id}/waveform", withMeetingID(h.waveform))
	mux.HandleFunc("GET /meetings/{id}/transcript", h.result(worker.OperationTranscribe))
	mux.HandleFunc("GET /meetings/{id}/summary", h.result(worker.OperationSummarize))
	for _, op := range []worker.Operation{worker.OperationTranscribe, worker.OperationSummarize} {
		path := "POST /meetings/{id}/" + string(op)
		mux.HandleFunc(path, h.command(op, false))
		mux.HandleFunc(path+"/retry", h.command(op, true))
	}
	mux.HandleFunc("/meetings/{id}/original", getOnly(withMeetingID(h.original)))
	return mux
}

func (h handlers) health(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok\n"))
}

func withMeetingID(handle func(http.ResponseWriter, *http.Request, int64)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			writeJSON(w, http.StatusBadRequest, api.Error{Code: "invalid_meeting_id"})
			return
		}
		handle(w, r, id)
	}
}

// ServeMux направляет HEAD в GET, а OpenRecording в PostgreSQL уже читает первую часть файла.
func getOnly(handle http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		handle(w, r)
	}
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		panic(http.ErrAbortHandler)
	}
}

func writeMeetingError(w http.ResponseWriter, err error, fields ...any) {
	status, code := http.StatusInternalServerError, "internal_error"
	switch {
	case errors.Is(err, storage.ErrDatabaseUnavailable):
		status, code = http.StatusServiceUnavailable, "database_unavailable"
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
	log := slog.With(fields...)
	if status == http.StatusInternalServerError {
		log.Error("request failed", "reason", code)
	} else {
		log.Warn("request rejected", "reason", code)
	}
	writeJSON(w, status, api.Error{Code: code})
}
