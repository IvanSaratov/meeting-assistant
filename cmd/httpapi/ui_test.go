package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWebFiles(t *testing.T) {
	routes := handlers{}.routes()
	for _, tc := range []struct {
		path, kind string
		status     int
	}{
		{"/", "text/html", 200},
		{"/?meeting=42", "text/html", 200},
		{"/assets/site.css", "text/css", 200},
		{"/assets/app.js", "javascript", 200},
		{"/assets/meetings.js", "javascript", 200},
		{"/assets/README.md", "", 404},
		{"/assets/", "", 404},
		{"/.env", "", 404},
		{"/meetings/12/missing", "", 404},
	} {
		t.Run(tc.path, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tc.path, nil)
			w := httptest.NewRecorder()
			routes.ServeHTTP(w, r)
			if w.Code != tc.status || !strings.Contains(w.Header().Get("Content-Type"), tc.kind) {
				t.Fatalf("status %d, content-type %q", w.Code, w.Header().Get("Content-Type"))
			}
			if tc.kind == "text/html" && (!strings.Contains(w.Body.String(), `lang="ru"`) || !strings.Contains(w.Body.String(), "/assets/app.js")) {
				t.Fatal("missing app entry")
			}
		})
	}
}
