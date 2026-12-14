package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

func TestUploadStreamsRecording(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body := []byte{0, 0xff, '\r', '\n', 1}
	req := httptest.NewRequest(http.MethodPost, "/meetings", bytes.NewReader(body)).WithContext(ctx)
	req.Header.Set("Idempotency-Key", "delivery-1")
	service := recordingStub{accept: func(gotCtx context.Context, key string, src io.Reader) (int64, error) {
		if gotCtx != ctx || key != "delivery-1" || src != req.Body {
			t.Fatal("expected the request context, delivery key and original stream")
		}
		got, err := io.ReadAll(src)
		if err != nil || !bytes.Equal(got, body) {
			t.Fatalf("received %x, %v; want %x", got, err, body)
		}
		return 42, nil
	}}

	w := httptest.NewRecorder()
	handlers{recordings: service}.routes().ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("status = %d, Content-Type = %q", w.Code, w.Header().Get("Content-Type"))
	}
	var response struct {
		MeetingID int64 `json:"meeting_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.MeetingID != 42 {
		t.Fatalf("unexpected upload response %q, error %v", w.Body.String(), err)
	}
}

func TestUploadRequiresOneDeliveryKey(t *testing.T) {
	for _, keys := range [][]string{nil, {"   "}, {"first", "second"}} {
		req := httptest.NewRequest(http.MethodPost, "/meetings", strings.NewReader("recording"))
		for _, key := range keys {
			req.Header.Add("Idempotency-Key", key)
		}
		w := httptest.NewRecorder()
		handlers{}.routes().ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Errorf("keys %q: status = %d, want 400", keys, w.Code)
		}
	}
}

func TestUploadHandlesErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{"empty", meetings.ErrRecordingEmpty, http.StatusBadRequest},
		{"too large", meetings.ErrRecordingTooLarge, http.StatusRequestEntityTooLarge},
		{"conflict", storage.ErrFileConflict, http.StatusConflict},
		{"internal", errors.New("database unavailable"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := recordingStub{accept: func(context.Context, string, io.Reader) (int64, error) {
				return 0, fmt.Errorf("private backend detail: %w", tc.err)
			}}
			req := httptest.NewRequest(http.MethodPost, "/meetings", nil)
			req.Header.Set("Idempotency-Key", "delivery-1")
			w := httptest.NewRecorder()
			handlers{recordings: service}.routes().ServeHTTP(w, req)
			if w.Code != tc.status || strings.Contains(w.Body.String(), "private backend detail") {
				t.Fatalf("status = %d, body = %q", w.Code, w.Body.String())
			}
		})
	}
}
