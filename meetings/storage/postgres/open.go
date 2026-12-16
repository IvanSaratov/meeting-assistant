package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/lib/pq"
)

var errNoDatabase = errors.New("PostgreSQL connection pool is not configured")

// Config задаёт подключение к PostgreSQL. По умолчанию пул открывает до 10
// соединений и ждёт подключения не дольше 5 секунд.
type Config struct {
	DSN string
	// Password используется, если пароль не задан в DSN или окружении.
	Password       string
	ConnectTimeout time.Duration
	MaxOpenConns   int
}

// Open открывает пул соединений и проверяет доступ к базе. Пул закрывает вызывающий код.
func Open(ctx context.Context, config Config) (*sql.DB, error) {
	cfg, err := config.driverConfig()
	if err != nil {
		return nil, err
	}
	return openPool(ctx, poolConnector{cfg}, cfg.ConnectTimeout, config.MaxOpenConns)
}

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
	// pq использует тот же Dialer для отмены запросов уже открытого соединения.
	d.startup, d.socket, d.stop = nil, nil, nil
	return conn, nil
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

func (c Config) driverConfig() (pq.Config, error) {
	if strings.TrimSpace(c.DSN) == "" {
		return pq.Config{}, errors.New("PostgreSQL address is required")
	}
	if c.ConnectTimeout < 0 || c.MaxOpenConns < 0 {
		return pq.Config{}, errors.New("PostgreSQL connection limits must be non-negative")
	}
	cfg, err := pq.NewConfig(c.DSN)
	if err != nil {
		// Ошибка разбора может содержать пароль из адреса.
		return pq.Config{}, errors.New("invalid PostgreSQL connection parameters")
	}
	if cfg.Password == "" {
		cfg.Password = c.Password
	}
	if c.ConnectTimeout == 0 {
		c.ConnectTimeout = 5 * time.Second
	}
	if cfg.ConnectTimeout <= 0 || cfg.ConnectTimeout > c.ConnectTimeout {
		cfg.ConnectTimeout = c.ConnectTimeout
	}
	return cfg, nil
}

func openPool(ctx context.Context, connector driver.Connector, timeout time.Duration, maxOpen int) (*sql.DB, error) {
	db := sql.OpenDB(connector)
	if maxOpen == 0 {
		maxOpen = 10
	}
	db.SetMaxOpenConns(maxOpen)

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// Драйвер может ждать приветствия сервера до своего сетевого таймаута.
	ready := make(chan error, 1)
	go func() {
		conn, err := db.Conn(ctx)
		if err == nil {
			err = conn.Close()
		}
		ready <- err
	}()
	var err error
	select {
	case err = <-ready:
	case <-ctx.Done():
		err = ctx.Err()
	}
	if cause := ctx.Err(); cause != nil {
		db.Close()
		return nil, cause
	}
	if err == nil {
		return db, nil
	}
	db.Close()
	var networkErr net.Error
	if errors.As(err, &networkErr) && networkErr.Timeout() {
		return nil, context.DeadlineExceeded
	}
	var serverErr *pq.Error
	if errors.As(err, &serverErr) {
		return nil, fmt.Errorf("PostgreSQL rejected the connection (SQLSTATE %s)", serverErr.Code)
	}
	return nil, errors.New("failed to connect to PostgreSQL")
}
