package ui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDefaultPollIntervals(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	page := w.Body.String()
	if !strings.Contains(page, `data-status-poll-ms="1500"`) || !strings.Contains(page, `data-list-poll-ms="4000"`) {
		t.Fatal("missing default poll intervals")
	}
}
