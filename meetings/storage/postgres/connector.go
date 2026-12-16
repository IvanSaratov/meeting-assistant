package postgres

import (
	"context"
	"database/sql/driver"
	"errors"
	"net"
	"time"

	"github.com/lib/pq"
)

type poolConnector struct{ cfg pq.Config }

func (poolConnector) Driver() driver.Driver { return &pq.Driver{} }

func (c poolConnector) Connect(ctx context.Context) (driver.Conn, error) {
	// В lib/pq v1.12.3 prefer-standby при отказе всех узлов повторяется без конца.
	// Делаем по одному обходу узлов с каждым условием.
	if c.cfg.TargetSessionAttrs == pq.TargetSessionAttrsPreferStandby {
		c.cfg.TargetSessionAttrs = pq.TargetSessionAttrsStandby
		conn, err := connect(ctx, c.cfg)
		if err == nil || ctx.Err() != nil {
			return conn, err
		}
		c.cfg.TargetSessionAttrs = pq.TargetSessionAttrsAny
	}
	return connect(ctx, c.cfg)
}

func connect(ctx context.Context, cfg pq.Config) (driver.Conn, error) {
	attempt, err := pq.NewConnectorConfig(cfg)
	if err != nil {
		return nil, errors.New("failed to configure the PostgreSQL driver")
	}
	d := &startupDialer{startup: ctx}
	attempt.Dialer(d)
	conn, err := attempt.Connect(ctx)
	if d.stop != nil {
		d.stop()
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		if d.socket != nil {
			d.socket.Close()
		}
		return nil, err
	}
	driverConn, ok := conn.(pqConn)
	if !ok || d.socket == nil {
		conn.Close()
		return nil, errors.New("unsupported PostgreSQL driver connection")
	}
	socket := d.socket
	// pq использует тот же Dialer для отмены запросов уже открытого соединения.
	d.startup, d.socket, d.stop = nil, nil, nil
	return &poolConn{pqConn: driverConn, socket: socket}, nil
}

// Сохраняем дополнительные интерфейсы lib/pq, которые использует database/sql.
type pqConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.NamedValueChecker
	driver.Pinger
	driver.SessionResetter
	driver.Validator
}

type poolConn struct {
	pqConn
	socket  net.Conn
	discard bool
}

func (c *poolConn) IsValid() bool {
	return !c.discard && c.pqConn.IsValid()
}

func (c *poolConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	// lib/pq начинает следить за отменой только после ответа на BEGIN.
	// Если сервер перестал отвечать, прерываем ожидание на самом сокете.
	stop := context.AfterFunc(ctx, func() { c.socket.Close() })
	finish := func() {
		if !stop() {
			c.discard = true
		}
	}
	tx, err := c.pqConn.BeginTx(ctx, opts)
	if err != nil {
		finish()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	return poolTx{tx, finish}, nil
}

type poolTx struct {
	driver.Tx
	finish func()
}

func (tx poolTx) Commit() error {
	defer tx.finish()
	return tx.Tx.Commit()
}

func (tx poolTx) Rollback() error {
	defer tx.finish()
	return tx.Tx.Rollback()
}

type startupDialer struct {
	net.Dialer
	startup context.Context
	socket  net.Conn
	stop    func() bool
}

func (d *startupDialer) DialTimeout(network, address string, timeout time.Duration) (net.Conn, error) {
	return net.DialTimeout(network, address, timeout)
}

func (d *startupDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if d.socket != nil {
		// При смене режима TLS pq может начать новую попытку, не закрыв предыдущую.
		d.stop()
		d.socket.Close()
	}
	conn, err := d.Dialer.DialContext(ctx, network, address)
	if err == nil && d.startup != nil {
		d.socket = conn
		// Контекст DialContext заканчивается раньше приветствия PostgreSQL.
		d.stop = context.AfterFunc(d.startup, func() { conn.Close() })
	}
	return conn, err
}
