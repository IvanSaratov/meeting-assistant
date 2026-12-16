package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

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
	h := handlers{recordings: recordingStub{open: func(ctx context.Context, id int64) (io.ReadCloser, error) {
		if id != 42 {
			return nil, storage.ErrFileNotFound
		}
		return stream, nil
	}}}
	w := requestAPI(h, "GET", "/meetings/42/original")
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
		err    error
		status int
	}{
		{fmt.Errorf("private: %w", storage.ErrFileNotFound), http.StatusNotFound},
		{errors.New("private"), http.StatusInternalServerError},
	} {
		h := handlers{recordings: recordingStub{open: func(context.Context, int64) (io.ReadCloser, error) {
			return nil, tc.err
		}}}
		w := requestAPI(h, "GET", "/meetings/42/original")
		if w.Code != tc.status || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("%v: status = %d, body = %q", tc.err, w.Code, w.Body.String())
		}
	}
}

func TestOriginalAbortsTruncatedDownload(t *testing.T) {
	stream := &originalStream{Reader: io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(io.ErrUnexpectedEOF))}
	h := handlers{recordings: recordingStub{open: func(context.Context, int64) (io.ReadCloser, error) {
		return stream, nil
	}}}
	defer func() {
		if r := recover(); r != http.ErrAbortHandler || !stream.closed {
			t.Fatalf("panic = %v, closed = %v", r, stream.closed)
		}
	}()
	requestAPI(h, "GET", "/meetings/42/original")
}

func TestOriginalOnlyOpensForGet(t *testing.T) {
	for _, method := range []string{http.MethodHead, http.MethodPost} {
		w := requestAPI(handlers{}, method, "/meetings/42/original")
		if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != http.MethodGet {
			t.Fatalf("%s: status = %d, Allow = %q", method, w.Code, w.Header().Get("Allow"))
		}
	}
}
