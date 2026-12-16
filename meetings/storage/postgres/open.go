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
	connector, err := pq.NewConnectorConfig(cfg)
	if err != nil {
		return nil, errors.New("failed to configure the PostgreSQL driver")
	}
	return openPool(ctx, connector, cfg.ConnectTimeout, config.MaxOpenConns)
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
