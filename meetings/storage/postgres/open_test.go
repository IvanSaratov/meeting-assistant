package postgres

import (
	"context"
	"database/sql/driver"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
)

type connectorFunc func(context.Context) (driver.Conn, error)

func (f connectorFunc) Connect(ctx context.Context) (driver.Conn, error) { return f(ctx) }
func (f connectorFunc) Driver() driver.Driver                            { return nil }

type stubConn struct {
	driver.Conn
	closed bool
}

func (c *stubConn) Close() error {
	c.closed = true
	return nil
}

func TestOpenRejectsInvalidConfig(t *testing.T) {
	const secret = "test-password"
	for _, cfg := range []Config{
		{},
		{DSN: "postgres://user:" + secret + "@localhost:badport/example"},
		{DSN: "host=test", MaxOpenConns: -1},
		{DSN: "host=test", ConnectTimeout: -time.Second},
	} {
		db, err := Open(context.Background(), cfg)
		if db != nil || err == nil {
			t.Fatal("expected a configuration error")
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatal("error message contains the password")
		}
	}
}

func TestDriverConfig(t *testing.T) {
	t.Setenv("PGPASSWORD", "")
	t.Setenv("PGCONNECT_TIMEOUT", "0")
	for _, tc := range []struct {
		cfg      Config
		password string
		timeout  time.Duration
	}{
		{Config{DSN: "host=test", Password: "fallback"}, "fallback", 5 * time.Second},
		{Config{DSN: "host=test password=explicit connect_timeout=3", Password: "fallback", ConnectTimeout: 8 * time.Second}, "explicit", 3 * time.Second},
		{Config{DSN: "host=test connect_timeout=30", ConnectTimeout: 8 * time.Second}, "", 8 * time.Second},
	} {
		got, err := tc.cfg.driverConfig()
		if err != nil {
			t.Fatal(err)
		}
		if got.Password != tc.password || got.ConnectTimeout != tc.timeout {
			t.Error("unexpected PostgreSQL password or timeout")
		}
	}
}

func TestOpenPoolReturnsReadyConnection(t *testing.T) {
	conn := &stubConn{}
	db, err := openPool(context.Background(), connectorFunc(func(ctx context.Context) (driver.Conn, error) {
		if _, ok := ctx.Deadline(); !ok {
			return nil, errors.New("expected a connection deadline")
		}
		return conn, nil
	}), time.Second, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := db.Stats().Idle; got != 1 {
		t.Errorf("got %d idle connections, want 1", got)
	}
	if got := db.Stats().MaxOpenConnections; got != 10 {
		t.Errorf("default connection limit = %d, want 10", got)
	}
	if err := db.Close(); err != nil || !conn.closed {
		t.Errorf("after Close: connection closed = %v, error = %v", conn.closed, err)
	}
}

func TestOpenPoolLimits(t *testing.T) {
	db, err := openPool(context.Background(), connectorFunc(func(ctx context.Context) (driver.Conn, error) {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > time.Second {
			t.Error("connection deadline exceeds the configured timeout")
		}
		return &stubConn{}, nil
	}), time.Second, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := db.Stats().MaxOpenConnections; got != 3 {
		t.Errorf("connection limit = %d, want 3", got)
	}
}

func TestOpenPoolHidesDriverErrors(t *testing.T) {
	const secret = "test-password"
	for _, tc := range []struct {
		name    string
		failure error
		want    string
	}{
		{"unavailable", errors.New(secret), "failed to connect to PostgreSQL"},
		{"rejected", &pq.Error{Code: "28P01", Message: secret}, "28P01"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := openPool(context.Background(), connectorFunc(func(context.Context) (driver.Conn, error) {
				return nil, tc.failure
			}), time.Second, 0)
			if db != nil || err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), secret) {
				t.Fatal("expected a connection error that omits the password")
			}
		})
	}
}

func TestOpenPoolConvertsNetworkTimeout(t *testing.T) {
	db, err := openPool(context.Background(), connectorFunc(func(context.Context) (driver.Conn, error) {
		return nil, &net.DNSError{IsTimeout: true}
	}), time.Second, 0)
	if db != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
}

func TestOpenPoolStopsWaitingOnDeadline(t *testing.T) {
	// Драйвер может продолжать подключение после отмены контекста.
	release := make(chan struct{})
	defer close(release)
	connector := connectorFunc(func(context.Context) (driver.Conn, error) {
		<-release
		return nil, errors.New("check complete")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		db, err := openPool(ctx, connector, time.Second, 0)
		if db != nil {
			db.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pool continued waiting for the driver after the deadline")
	}
}
