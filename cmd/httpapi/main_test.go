package main

import (
	"bytes"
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
	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage/postgres"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

type recordingStub struct {
	start  func(context.Context, int64, worker.Operation) (meetings.StartResult, error)
	retry  func(context.Context, int64, worker.Operation) (meetings.StartResult, error)
	read   func(context.Context, int64, worker.Operation) (string, error)
	open   func(context.Context, int64) (io.ReadCloser, error)
	accept func(context.Context, string, io.Reader) (int64, error)
	list   func(context.Context) ([]meetings.MeetingListItem, error)
	status func(context.Context, int64) (meetings.MeetingStatus, error)
}

func (s recordingStub) ReadResult(ctx context.Context, id int64, op worker.Operation) (string, error) {
	return s.read(ctx, id, op)
}

func (s recordingStub) Start(ctx context.Context, id int64, op worker.Operation) (meetings.StartResult, error) {
	return s.start(ctx, id, op)
}

func (s recordingStub) Retry(ctx context.Context, id int64, op worker.Operation) (meetings.StartResult, error) {
	return s.retry(ctx, id, op)
}

func (s recordingStub) List(ctx context.Context) ([]meetings.MeetingListItem, error) {
	return s.list(ctx)
}

func (s recordingStub) Status(ctx context.Context, id int64) (meetings.MeetingStatus, error) {
	return s.status(ctx, id)
}

func (s recordingStub) OpenRecording(ctx context.Context, id int64) (io.ReadCloser, error) {
	return s.open(ctx, id)
}

func (s recordingStub) AcceptRecording(ctx context.Context, key string, src io.Reader) (int64, error) {
	return s.accept(ctx, key, src)
}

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

type workerFunc func(context.Context) error

func (f workerFunc) Run(ctx context.Context) error { return f(ctx) }

func testListener(t *testing.T, addr string) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	return listener
}

func TestServeHandlesRequestsWhileWorkerBusy(t *testing.T) {
	env := map[string]string{"DATABASE_URL": "host=test dbname=meetings", "HTTP_ADDR": "127.0.0.1:0", "RECORDING_MAX_BYTES": "3"}
	get := func(name string) string { return env[name] }
	cfg, err := loadConfig(get)
	if err != nil {
		t.Fatal(err)
	}
	app, err := newApplication(nil, cfg, get)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	app.worker = workerFunc(func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	listener := testListener(t, cfg.http.addr)
	addr := listener.Addr().String()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.serve(ctx, listener, cfg.http) }()
	select {
	case <-started:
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

func TestServeStopsWorkerOnHTTPFailure(t *testing.T) {
	listener := testListener(t, "127.0.0.1:0")
	listener.Close()
	stopped := make(chan struct{})
	app := application{worker: workerFunc(func(ctx context.Context) error {
		<-ctx.Done()
		close(stopped)
		return ctx.Err()
	})}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := app.serve(ctx, listener, httpConfig{})
	if !errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
		t.Fatalf("expected immediate HTTP failure, got %v (context: %v)", err, ctx.Err())
	}
	select {
	case <-stopped:
	default:
		t.Fatal("server returned before the worker stopped")
	}
}

func TestServeMarksInterruptedTasksAfterWorkerTimeout(t *testing.T) {
	for _, fail := range []bool{false, true} {
		open, mock := testPool(t)
		db, err := open(context.Background(), postgres.Config{DSN: "host=test dbname=meetings"})
		if err != nil {
			t.Fatal(err)
		}
		update := mock.ExpectQuery("UPDATE processing_tasks")
		if fail {
			update.WillReturnError(errors.New("private database details"))
		} else {
			update.WillReturnRows(sqlmock.NewRows([]string{"id", "meeting_id", "operation", "attempt"}).AddRow(1, 2, "transcribe", 1))
		}
		app := application{
			queue:          postgres.NewMetadataStore(db),
			cleanupTimeout: time.Second,
			worker: workerFunc(func(ctx context.Context) error {
				<-ctx.Done()
				return worker.ErrShutdownTimeout
			}),
		}
		listener := testListener(t, "127.0.0.1:0")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err = app.serve(ctx, listener, httpConfig{shutdownTimeout: time.Second})
		if !fail && err != nil || fail && (err == nil || strings.Contains(err.Error(), "private")) {
			t.Fatalf("failed update = %t, got %v", fail, err)
		}
	}
}

func TestServeReportsUnexpectedWorkerCancellation(t *testing.T) {
	listener := testListener(t, "127.0.0.1:0")
	app := application{worker: workerFunc(func(context.Context) error { return context.Canceled })}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := app.serve(ctx, listener, httpConfig{shutdownTimeout: time.Second})
	if err == nil || !strings.Contains(err.Error(), "worker") || ctx.Err() != nil {
		t.Fatalf("expected worker failure, got %v", err)
	}
}

func TestServeHTTPStopsBlockedRequestsOnTimeout(t *testing.T) {
	for _, request := range []string{"POST /meetings", "GET /meetings/1/original"} {
		t.Run(request, func(t *testing.T) { checkStalledRequest(t, request) })
	}
}

func checkStalledRequest(t *testing.T, request string) {
	t.Helper()
	listener := testListener(t, "127.0.0.1:0")
	started := make(chan struct{})
	finished := make(chan error, 1)
	release := make(chan struct{})
	defer close(release)
	h := handlers{recordings: recordingStub{
		accept: func(_ context.Context, _ string, src io.Reader) (int64, error) {
			close(started)
			_, err := io.ReadAll(src)
			finished <- err
			return 0, err
		},
		open: func(ctx context.Context, _ int64) (io.ReadCloser, error) {
			close(started)
			select {
			case <-ctx.Done():
			case <-release:
				return nil, errors.New("test cleanup")
			}
			finished <- ctx.Err()
			return nil, ctx.Err()
		},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serveHTTP(ctx, listener, h, httpConfig{shutdownTimeout: 30 * time.Millisecond}) }()
	conn, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, request+" HTTP/1.1\r\nHost: localhost\r\nIdempotency-Key: stalled\r\nContent-Length: 4\r\n\r\na"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("request did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected shutdown timeout, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("HTTP shutdown blocked on the request")
	}
	select {
	case err := <-finished:
		if err == nil {
			t.Fatal("request was not interrupted")
		}
	default:
		t.Fatal("request still running after HTTP shutdown")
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
	mock.ExpectQuery("UPDATE processing_tasks").WillReturnError(errors.New("private database details"))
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
	mock.ExpectQuery("UPDATE processing_tasks").WillReturnRows(sqlmock.NewRows([]string{"id", "meeting_id", "operation", "attempt"}))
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
