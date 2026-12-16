// Package ui содержит встроенный веб-клиент.
package ui

import (
	"embed"
	"net/http"
)

//go:embed index.html assets
var files embed.FS

func Register(mux *http.ServeMux) {
	static := http.FileServerFS(files)
	mux.Handle("GET /assets/{file}", static)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; media-src 'self' blob:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		static.ServeHTTP(w, r)
	})
}
