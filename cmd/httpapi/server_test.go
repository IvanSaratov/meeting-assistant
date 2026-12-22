package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage/postgres"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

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
	env := serverEnv()
	env["RECORDING_MAX_MB"] = "1"
	cfg, err := loadConfig(env.get)
	if err != nil {
		t.Fatal(err)
	}
	cfg.recordings.Files = postgres.NewFileStore(nil)
	app, err := newApplication(nil, cfg)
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
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+"/meetings", strings.NewReader(strings.Repeat("x", 1<<20+1)))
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
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(cfg.http.shutdownTimeout + time.Second):
		t.Fatal("server did not stop after cancellation")
	}
}

func TestServeStopsWorkerOnHTTPFailure(t *testing.T) {
	listener := testListener(t, "127.0.0.1:0")
	listener.Close()
	stopped := make(chan struct{})
	waveformsStopped := make(chan struct{})
	app := application{worker: workerFunc(func(ctx context.Context) error {
		<-ctx.Done()
		close(stopped)
		return ctx.Err()
	})}
	app.runWaveforms = func(ctx context.Context) {
		<-ctx.Done()
		close(waveformsStopped)
	}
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
	select {
	case <-waveformsStopped:
	default:
		t.Fatal("server returned before waveform processing stopped")
	}
}

func TestServeMarksInterruptedTasksAfterWorkerTimeout(t *testing.T) {
	for _, fail := range []bool{false, true} {
		called := false
		app := application{
			failInterruptedTasks: func(ctx context.Context) error {
				called = true
				if fail {
					return errors.New("private database details")
				}
				return ctx.Err()
			},
			cleanupTimeout: time.Second,
			worker: workerFunc(func(ctx context.Context) error {
				<-ctx.Done()
				return worker.ErrShutdownTimeout
			}),
		}
		listener := testListener(t, "127.0.0.1:0")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := app.serve(ctx, listener, httpConfig{shutdownTimeout: time.Second})
		if !called || (err != nil) != fail || err != nil && strings.Contains(err.Error(), "private") {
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
	go func() {
		done <- serveHTTP(ctx, listener, h.routes(), httpConfig{shutdownTimeout: 30 * time.Millisecond})
	}()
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

func TestWorkerRestartsAfterDatabaseOutage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		permanent := errors.New("invalid schema")
		runs, attempts := 0, 0
		app := application{
			worker: workerFunc(func(context.Context) error {
				runs++
				if runs == 1 {
					return storage.ErrDatabaseUnavailable
				}
				return permanent
			}),
			failInterruptedTasks: func(ctx context.Context) error {
				attempts++
				switch attempts {
				case 1:
					return storage.ErrDatabaseUnavailable
				case 2:
					<-ctx.Done()
					return errors.New("query canceled")
				default:
					return nil
				}
			},
		}
		start := time.Now()
		err := app.runWorker(ctx)
		if !errors.Is(err, permanent) || runs != 2 || attempts != 3 {
			t.Fatalf("worker ran %d times after %d recovery attempts: %v", runs, attempts, err)
		}
		if elapsed := time.Since(start); elapsed != 6750*time.Millisecond {
			t.Fatalf("unexpected time for three attempts including one timeout: %v", elapsed)
		}
	})
}

func TestStopDuringRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		runs := 0
		app := application{
			worker: workerFunc(func(context.Context) error {
				runs++
				return storage.ErrDatabaseUnavailable
			}),
			failInterruptedTasks: func(context.Context) error {
				t.Error("recovery started after shutdown")
				return nil
			},
		}
		done := make(chan error, 1)
		go func() { done <- app.runWorker(ctx) }()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) || runs != 1 {
			t.Fatalf("shutdown: %v, worker ran %d times", err, runs)
		}
	})
}
