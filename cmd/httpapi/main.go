package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage/postgres"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "HTTP listen address")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, *addr, postgres.Open, net.Listen)
	stop()
	if err != nil {
		slog.Error("HTTP server failed", "error", err)
		os.Exit(1)
	}
}

func run(
	ctx context.Context, addr string,
	openDB func(context.Context, string) (*sql.DB, error),
	listen func(string, string) (net.Listener, error),
) error {
	db, err := openDB(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return fmt.Errorf("open PostgreSQL using DATABASE_URL: %w", err)
	}
	defer db.Close()
	recordings, err := newRecordingService(db)
	if err != nil {
		return err
	}
	listener, err := listen("tcp", addr)
	if err != nil {
		return err
	}
	slog.Info("HTTP server listening", "addr", listener.Addr().String())
	return serve(ctx, listener, handlers{recordings: recordings})
}

func newRecordingService(db *sql.DB) (*meetings.RecordingService, error) {
	return meetings.NewRecordingService(meetings.RecordingConfig{
		Metadata: postgres.NewMetadataStore(db),
		Files:    postgres.NewFileStore(db),
	})
}

type handlers struct {
	recordings interface {
		OpenRecording(context.Context, int64) (io.ReadCloser, error)
	}
}

func (h handlers) health(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok\n"))
}

func (h handlers) original(w http.ResponseWriter, r *http.Request) {
	// Открытие оригинала запускает чтение его частей из хранилища даже для HEAD.
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid meeting ID", http.StatusBadRequest)
		return
	}
	original, err := h.recordings.OpenRecording(r.Context(), id)
	if errors.Is(err, storage.ErrFileNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	defer original.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="meeting-%d-original"`, id))
	if _, err := io.Copy(w, original); err != nil {
		// Обрыв соединения сообщает клиенту, что оригинал получен не полностью.
		panic(http.ErrAbortHandler)
	}
}

func (h handlers) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", h.health)
	mux.HandleFunc("/meetings/{id}/original", h.original)
	return mux
}

func serve(ctx context.Context, listener net.Listener, h handlers) error {
	if ctx.Err() != nil {
		return listener.Close()
	}

	server := &http.Server{
		Handler:           h.routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(listener) }()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
		// Исходный контекст уже отменён. Даём активным запросам до пяти секунд.
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		shutdownErr := server.Shutdown(shutdownCtx)
		// Ждём закрытия слушателя, даже если отмена пришла при запуске.
		err := <-serveErr
		if errors.Is(err, http.ErrServerClosed) {
			return shutdownErr
		}
		return errors.Join(shutdownErr, err)
	}
}
