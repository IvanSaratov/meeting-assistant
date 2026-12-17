package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage/postgres"
)

func TestLogLevel(t *testing.T) {
	var output bytes.Buffer
	log, err := newLogger(&output, "DEBUG")
	if err != nil {
		t.Fatal(err)
	}
	log.Debug("ready")
	log.Error("failed")
	if !strings.Contains(output.String(), `"level":"DEBUG"`) || !strings.Contains(output.String(), `"level":"ERROR"`) ||
		strings.Contains(output.String(), "stacktrace") {
		t.Fatal("expected debug and error events without stack traces")
	}
	output.Reset()
	log, err = newLogger(&output, "warn")
	if err != nil {
		t.Fatal(err)
	}
	log.Info("skipped")
	log.Warn("included")
	if strings.Contains(output.String(), "skipped") || !strings.Contains(output.String(), "included") {
		t.Fatal("expected only warnings and errors")
	}
	if _, err := newLogger(&output, "private"); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("expected a safe LOG_LEVEL error")
	}
}

func TestRunRequiresDatabaseBeforeListen(t *testing.T) {
	err := run(context.Background(), func(string) string { return "" }, postgres.Open, net.Listen)
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("expected database configuration error before listen, got %v", err)
	}
}

func TestRunClosesPoolOnStartupFailure(t *testing.T) {
	for _, setting := range []string{"FILE_STORE", "HTTP_ADDR"} {
		env := map[string]string{"DATABASE_URL": "host=test dbname=meetings", setting: "private"}
		open, mock := testPool(t)
		mock.ExpectClose()
		err := run(t.Context(), func(name string) string { return env[name] }, open, net.Listen)
		if err == nil || !strings.Contains(err.Error(), setting) || strings.Contains(err.Error(), "private") {
			t.Fatalf("expected safe error for %s, got %v", setting, err)
		}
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
	mock.ExpectBegin().WillReturnError(errors.New("private database details"))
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

func TestRunStartsWorkerAfterRecovery(t *testing.T) {
	env := map[string]string{"DATABASE_URL": "host=test dbname=meetings", "HTTP_ADDR": "127.0.0.1:0"}
	open, mock := testPool(t)
	mock.ExpectBegin()
	mock.ExpectExec("LOCK TABLE processing_tasks").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("UPDATE processing_tasks").WillReturnRows(sqlmock.NewRows([]string{"id", "meeting_id", "operation", "attempt"}))
	mock.ExpectCommit()
	// Прерываем первый Claim, чтобы тест завершился сразу после запуска воркера.
	mock.ExpectBegin().WillReturnError(errors.New("private database details"))
	mock.ExpectClose()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := run(ctx, func(name string) string { return env[name] }, open, net.Listen)
	if ctx.Err() != nil || err == nil || !strings.Contains(err.Error(), "worker") || strings.Contains(err.Error(), "private") {
		t.Fatalf("expected immediate safe worker error, got %v (context: %v)", err, ctx.Err())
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
