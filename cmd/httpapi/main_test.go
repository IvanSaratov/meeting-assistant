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
	t.Setenv("DATABASE_URL", "")
	err := run(context.Background(), "invalid address", postgres.Open, net.Listen)
	var addrErr *net.OpError
	if err == nil || errors.As(err, &addrErr) || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("expected database configuration error before listen, got %v", err)
	}
}

func TestRunServesHealthUntilCanceled(t *testing.T) {
	t.Setenv("DATABASE_URL", "host=test dbname=meetings")
	open := testPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, "127.0.0.1:0", open, func(network, addr string) (net.Listener, error) {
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
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestRunClosesPoolOnListenFailure(t *testing.T) {
	t.Setenv("DATABASE_URL", "host=test dbname=meetings")
	open := testPool(t)
	err := run(context.Background(), "invalid address", open, net.Listen)
	var addrErr *net.OpError
	if !errors.As(err, &addrErr) {
		t.Fatalf("expected listen error, got %v", err)
	}
}

func testPool(t *testing.T) func(context.Context, string) (*sql.DB, error) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectClose()
	t.Cleanup(func() {
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
		db.Close()
	})
	return func(_ context.Context, dsn string) (*sql.DB, error) {
		if dsn != "host=test dbname=meetings" {
			return nil, errors.New("unexpected DSN")
		}
		return db, nil
	}
}
