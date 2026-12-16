package main

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage/postgres"
)

type recordingStub struct {
	open   func(context.Context, int64) (io.ReadCloser, error)
	accept func(context.Context, string, io.Reader) (int64, error)
}

func (s recordingStub) OpenRecording(ctx context.Context, id int64) (io.ReadCloser, error) {
	return s.open(ctx, id)
}

func (s recordingStub) AcceptRecording(ctx context.Context, key string, src io.Reader) (int64, error) {
	return s.accept(ctx, key, src)
}

func TestRunRequiresDatabaseBeforeListen(t *testing.T) {
	err := run(context.Background(), func(string) string { return "" }, postgres.Open, net.Listen)
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("expected database configuration error before listen, got %v", err)
	}
}

func TestRunServesHealthUntilCanceled(t *testing.T) {
	env := map[string]string{"DATABASE_URL": "host=test dbname=meetings", "HTTP_ADDR": "127.0.0.1:0", "RECORDING_MAX_BYTES": "3"}
	open, mock := testPool(t)
	mock.ExpectExec("UPDATE processing_tasks").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectClose()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, func(name string) string { return env[name] }, open, func(network, addr string) (net.Listener, error) {
			l, err := net.Listen(network, addr)
			if err == nil {
				started <- l.Addr().String()
			}
			return l, err
		})
	}()
	var addr string
	select {
	case addr = <-started:
	case err := <-done:
		t.Fatalf("startup failed: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	client := http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://" + addr + "/health")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || string(body) != "ok\n" {
		t.Fatalf("GET /health: status=%d body=%q err=%v", resp.StatusCode, body, err)
	}
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+"/meetings", strings.NewReader("four"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Idempotency-Key", "oversize")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("configured recording limit ignored, status=%d", resp.StatusCode)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestRunClosesPoolOnListenFailure(t *testing.T) {
	env := map[string]string{"DATABASE_URL": "host=test dbname=meetings", "HTTP_ADDR": "private"}
	open, mock := testPool(t)
	mock.ExpectClose()
	err := run(context.Background(), func(name string) string { return env[name] }, open, net.Listen)
	if err == nil || !strings.Contains(err.Error(), "HTTP_ADDR") || strings.Contains(err.Error(), "private") {
		t.Fatalf("expected listen error, got %v", err)
	}
}

func TestRunCanceledBeforeRecovery(t *testing.T) {
	env := map[string]string{"DATABASE_URL": "host=test dbname=meetings", "HTTP_ADDR": "127.0.0.1:0"}
	open, mock := testPool(t)
	mock.ExpectClose()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := run(ctx, func(name string) string { return env[name] }, open, func(network, addr string) (net.Listener, error) {
		l, err := net.Listen(network, addr)
		cancel()
		return l, err
	})
	if err != nil {
		t.Fatalf("unexpected startup error on cancellation: %v", err)
	}
}

func TestRunStopsOnRecoveryFailure(t *testing.T) {
	env := map[string]string{"DATABASE_URL": "host=test dbname=meetings", "HTTP_ADDR": "127.0.0.1:0"}
	open, mock := testPool(t)
	mock.ExpectExec("UPDATE processing_tasks").WillReturnError(errors.New("private database details"))
	mock.ExpectClose()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var listener net.Listener
	err := run(ctx, func(name string) string { return env[name] }, open, func(network, addr string) (net.Listener, error) {
		l, err := net.Listen(network, addr)
		listener = l
		return l, err
	})
	if err == nil || !strings.Contains(err.Error(), "recover") || strings.Contains(err.Error(), "private") {
		t.Fatalf("expected safe recovery error, got %v", err)
	}
	if listener == nil || !errors.Is(listener.Close(), net.ErrClosed) {
		t.Fatal("expected listener to be closed on recovery failure")
	}
}

func testPool(t *testing.T) (func(context.Context, postgres.Config) (*sql.DB, error), sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
		db.Close()
	})
	return func(_ context.Context, cfg postgres.Config) (*sql.DB, error) {
		if cfg.DSN != "host=test dbname=meetings" {
			return nil, errors.New("unexpected DSN")
		}
		return db, nil
	}, mock
}
