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

func TestOpenRejectsInvalidDSN(t *testing.T) {
	const secret = "test-password"
	for _, dsn := range []string{"", "postgres://user:" + secret + "@localhost:badport/example"} {
		db, err := Open(context.Background(), dsn)
		if db != nil || err == nil {
			t.Fatal("expected a configuration error")
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatal("error message contains the password")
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
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got := db.Stats().Idle; got != 1 {
		t.Errorf("got %d idle connections, want 1", got)
	}
	if err := db.Close(); err != nil || !conn.closed {
		t.Errorf("after Close: connection closed = %v, error = %v", conn.closed, err)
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
			}))
			if db != nil || err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), secret) {
				t.Fatal("expected a connection error that omits the password")
			}
		})
	}
}

func TestOpenPoolConvertsNetworkTimeout(t *testing.T) {
	db, err := openPool(context.Background(), connectorFunc(func(context.Context) (driver.Conn, error) {
		return nil, &net.DNSError{IsTimeout: true}
	}))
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
		db, err := openPool(ctx, connector)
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
