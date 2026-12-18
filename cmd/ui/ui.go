package ui

import (
	"bytes"
	"embed"
	"html/template"
	"net/http"
	"time"
)

//go:embed index.html assets
var files embed.FS

var index = template.Must(template.ParseFS(files, "index.html"))

// PollIntervals задаёт интервалы обновления статуса открытой встречи и списка.
// Нулевые значения оставляют интервалы по умолчанию.
type PollIntervals struct {
	Status time.Duration
	List   time.Duration
}

func Register(mux *http.ServeMux) {
	PollIntervals{}.Register(mux)
}

func (p PollIntervals) Register(mux *http.ServeMux) {
	if p.Status == 0 {
		p.Status = 1500 * time.Millisecond
	}
	if p.List == 0 {
		p.List = 4 * time.Second
	}
	var page bytes.Buffer
	if err := index.Execute(&page, p); err != nil {
		panic(err)
	}
	mux.Handle("GET /assets/{file}", http.FileServerFS(files))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; media-src 'self' blob:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(page.Bytes()))
	})
}
