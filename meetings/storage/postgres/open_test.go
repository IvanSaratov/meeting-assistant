package postgres

import (
	"context"
	"database/sql/driver"
	"encoding/binary"
	"errors"
	"io"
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

func TestOpenPool(t *testing.T) {
	for _, tc := range []struct{ limit, want int }{{0, 10}, {3, 3}} {
		conn := &stubConn{}
		db, err := openPool(t.Context(), connectorFunc(func(ctx context.Context) (driver.Conn, error) {
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > time.Second {
				return nil, errors.New("missing or excessive connection timeout")
			}
			return conn, nil
		}), time.Second, tc.limit)
		if err != nil {
			t.Fatal(err)
		}
		stats := db.Stats()
		if stats.Idle != 1 || stats.MaxOpenConnections != tc.want {
			t.Errorf("limit %d: got %d idle and max %d, want 1 and %d", tc.limit, stats.Idle, stats.MaxOpenConnections, tc.want)
		}
		if err := db.Close(); err != nil || !conn.closed {
			t.Errorf("after Close: connection closed = %v, error = %v", conn.closed, err)
		}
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

func TestOpenClosesUnfinishedConnections(t *testing.T) {
	t.Setenv("PGCONNECT_TIMEOUT", "0")
	for _, mode := range []string{"disable", "prefer", "allow"} {
		t.Run(mode, func(t *testing.T) {
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			accept := func(wantTLS bool) *net.TCPConn {
				t.Helper()
				deadline := time.Now().Add(2 * time.Second)
				listener.SetDeadline(deadline)
				conn, err := listener.AcceptTCP()
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { conn.Close() })
				conn.SetDeadline(deadline)
				var header [8]byte
				if _, err := io.ReadFull(conn, header[:]); err != nil {
					t.Fatal(err)
				}
				const sslRequest = 80877103
				if tls := binary.BigEndian.Uint32(header[4:]) == sslRequest; tls != wantTLS {
					t.Fatalf("TLS negotiation = %v, want %v", tls, wantTLS)
				}
				return conn
			}
			checkClosed := func(conn *net.TCPConn) {
				t.Helper()
				conn.SetReadDeadline(time.Now().Add(2 * time.Second))
				if _, err := io.Copy(io.Discard, conn); err != nil {
					t.Errorf("expected client to close connection: %v", err)
				}
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cfg := Config{DSN: "postgres://test@" + listener.Addr().String() + "/test?sslmode=" + mode}
			done := make(chan error, 1)
			go func() {
				db, err := Open(ctx, cfg)
				if db != nil {
					db.Close()
				}
				done <- err
			}()
			conn := accept(mode == "prefer")
			if mode != "disable" {
				// Сервер отвергает первую попытку, но продолжает читать до закрытия клиентом.
				if err := conn.CloseWrite(); err != nil {
					t.Fatal(err)
				}
				next := accept(mode == "allow")
				checkClosed(conn)
				conn = next
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("Open returned %v, want context.Canceled", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("Open did not return after cancellation")
			}
			checkClosed(conn)
		})
	}
}

func TestOpenStopsAfterStandbyAndFallbackFail(t *testing.T) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	listener.SetDeadline(time.Now().Add(2 * time.Second))
	cfg := Config{DSN: "postgres://test@" + listener.Addr().String() + "/test?sslmode=disable&target_session_attrs=prefer-standby"}
	done := make(chan error, 1)
	go func() {
		db, err := Open(t.Context(), cfg)
		if db != nil {
			db.Close()
		}
		done <- err
	}()
	for range 2 {
		conn, err := listener.AcceptTCP()
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
	}
	select {
	case err := <-done:
		if err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected a connection error after two attempts, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("connection attempts continued after exhausting all hosts")
	}
}

type stalledConn struct {
	pqConn
	socket net.Conn
}

func (c stalledConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	_, err := c.socket.Read(make([]byte, 1))
	return nil, err
}

func (c stalledConn) IsValid() bool { return true }

func TestRecoveryCancelsStalledBegin(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	conn := poolConn{pqConn: stalledConn{socket: client}, socket: client}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := conn.BeginTx(ctx, driver.TxOptions{})
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) || conn.IsValid() {
			t.Fatalf("stalled BEGIN: error %v, connection valid %t", err, conn.IsValid())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("still waiting for a reply to BEGIN after deadline")
	}
}

func TestPoolRecoversAfterCanceledQuery(t *testing.T) {
	db := testDB(t)
	db.SetMaxOpenConns(1)

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := db.ExecContext(ctx, "SELECT pg_sleep(5)"); err == nil || ctx.Err() != context.DeadlineExceeded {
		t.Fatalf("expected deadline to interrupt query, got %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("query continued after cancellation")
	}

	retry, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	var value int
	if err := db.QueryRowContext(retry, "SELECT 1").Scan(&value); err != nil || value != 1 {
		t.Fatalf("query after cancellation = %d, error = %v", value, err)
	}
}
