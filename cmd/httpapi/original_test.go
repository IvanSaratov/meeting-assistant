package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

func TestOriginalRejectsInvalidMeetingIDs(t *testing.T) {
	for _, id := range []string{"letters", "0", "-1", "9223372036854775808"} {
		t.Run(id, func(t *testing.T) {
			w := httptest.NewRecorder()
			handlers{}.routes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/meetings/"+id+"/original", nil))
			if w.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", w.Code)
			}
		})
	}
}

type openRecordingFunc func(context.Context, int64) (io.ReadCloser, error)

func (f openRecordingFunc) OpenRecording(ctx context.Context, id int64) (io.ReadCloser, error) {
	return f(ctx, id)
}

type originalStream struct {
	io.Reader
	closed bool
}

func (s *originalStream) Close() error {
	s.closed = true
	return nil
}

func TestOriginalDownloadsExactBytes(t *testing.T) {
	want := []byte{0, 0xff, '\r', '\n', 1}
	stream := &originalStream{Reader: bytes.NewReader(want)}
	h := handlers{recordings: openRecordingFunc(func(ctx context.Context, id int64) (io.ReadCloser, error) {
		if id != 42 {
			return nil, storage.ErrFileNotFound
		}
		return stream, nil
	})}
	w := httptest.NewRecorder()
	h.routes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/meetings/42/original", nil))
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), want) || !stream.closed {
		t.Fatalf("status = %d, body = %x, closed = %v", w.Code, w.Body.Bytes(), stream.closed)
	}
	if got := w.Header().Get("Content-Type"); got != "application/octet-stream" {
		t.Errorf("Content-Type = %q", got)
	}
	disposition, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
	if err != nil || disposition != "attachment" || params["filename"] == "" {
		t.Errorf("Content-Disposition = %q", w.Header().Get("Content-Disposition"))
	}
}

func TestOriginalHandlesOpenErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{"missing", fmt.Errorf("private backend detail: %w", storage.ErrFileNotFound), http.StatusNotFound},
		{"internal", errors.New("private backend detail"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := handlers{recordings: openRecordingFunc(func(context.Context, int64) (io.ReadCloser, error) {
				return nil, tc.err
			})}
			w := httptest.NewRecorder()
			h.routes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/meetings/42/original", nil))
			if w.Code != tc.status || strings.Contains(w.Body.String(), "private backend detail") {
				t.Fatalf("status = %d, body = %q", w.Code, w.Body.String())
			}
		})
	}
}

func TestOriginalAbortsTruncatedDownload(t *testing.T) {
	stream := &originalStream{Reader: io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(io.ErrUnexpectedEOF))}
	h := handlers{recordings: openRecordingFunc(func(context.Context, int64) (io.ReadCloser, error) {
		return stream, nil
	})}
	defer func() {
		if r := recover(); r != http.ErrAbortHandler || !stream.closed {
			t.Fatalf("panic = %v, closed = %v", r, stream.closed)
		}
	}()
	h.routes().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/meetings/42/original", nil))
}

func TestOriginalOnlyOpensForGet(t *testing.T) {
	h := handlers{recordings: openRecordingFunc(func(context.Context, int64) (io.ReadCloser, error) {
		t.Fatal("unexpected lookup for an unsupported method")
		return nil, nil
	})}
	for _, method := range []string{http.MethodHead, http.MethodPost} {
		w := httptest.NewRecorder()
		h.routes().ServeHTTP(w, httptest.NewRequest(method, "/meetings/42/original", nil))
		if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != http.MethodGet {
			t.Fatalf("%s: status = %d, Allow = %q", method, w.Code, w.Header().Get("Allow"))
		}
	}
}
