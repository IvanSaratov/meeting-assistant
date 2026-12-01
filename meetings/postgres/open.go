// Пакет postgres подключает библиотеку к PostgreSQL.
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

const connectTimeout = 5 * time.Second

// Open открывает пул соединений и проверяет доступ к базе. Пул закрывает вызывающий код.
func Open(ctx context.Context, dsn string) (*sql.DB, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("не задан адрес PostgreSQL")
	}
	cfg, err := pq.NewConfig(dsn)
	if err != nil {
		// Ошибка разбора может содержать пароль из адреса.
		return nil, errors.New("некорректные параметры подключения к PostgreSQL")
	}
	if cfg.ConnectTimeout <= 0 || cfg.ConnectTimeout > connectTimeout {
		cfg.ConnectTimeout = connectTimeout
	}
	connector, err := pq.NewConnectorConfig(cfg)
	if err != nil {
		return nil, errors.New("не удалось настроить драйвер PostgreSQL")
	}
	return openPool(ctx, connector)
}

func openPool(ctx context.Context, connector driver.Connector) (*sql.DB, error) {
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(10)

	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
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
		return nil, fmt.Errorf("PostgreSQL отклонил подключение (SQLSTATE %s)", serverErr.Code)
	}
	return nil, errors.New("не удалось подключиться к PostgreSQL")
}
