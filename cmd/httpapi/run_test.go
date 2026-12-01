package main

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

type testListener struct {
	accept   func() error
	closed   chan struct{}
	closeErr error
}

func (l *testListener) Accept() (net.Conn, error) { return nil, l.accept() }
func (l *testListener) Addr() net.Addr            { return &net.TCPAddr{} }

func (l *testListener) Close() error {
	close(l.closed)
	return l.closeErr
}

func TestServeClosesListenerWhenAlreadyCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	for _, closeErr := range []error{nil, errors.New("ошибка закрытия")} {
		listener := &testListener{closed: make(chan struct{}), closeErr: closeErr}
		listener.accept = func() error { return errors.New("начат приём после отмены") }
		if err := serve(ctx, listener); !errors.Is(err, closeErr) {
			t.Fatalf("возвращена ошибка %v, ожидалась %v", err, closeErr)
		}
		select {
		case <-listener.closed:
		default:
			t.Fatal("serve вернулась до закрытия слушателя")
		}
	}
}

func TestServeStopsOnCancel(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"success", nil},
		{"close error", errors.New("ошибка закрытия")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			listener := &testListener{closed: make(chan struct{}), closeErr: tc.err}
			listener.accept = func() error {
				cancel()
				select {
				case <-listener.closed:
					return net.ErrClosed
				case <-time.After(3 * time.Second):
					return errors.New("сервер не закрыл listener после отмены")
				}
			}
			if err := serve(ctx, listener); !errors.Is(err, tc.err) {
				t.Fatalf("возвращена ошибка %v, ожидалась %v", err, tc.err)
			}
			select {
			case <-listener.closed:
			default:
				t.Fatal("сервер завершился с открытым listener")
			}
		})
	}
}

func TestServeReturnsAcceptError(t *testing.T) {
	want := errors.New("ошибка приёма соединения")
	listener := &testListener{
		accept: func() error { return want },
		closed: make(chan struct{}),
	}
	if err := serve(context.Background(), listener); !errors.Is(err, want) {
		t.Fatalf("возвращена ошибка %v, ожидалась %v", err, want)
	}
}
