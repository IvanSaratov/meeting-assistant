package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

type registrationConn struct {
	userQueryConn
	exec       func(string) (driver.Result, error)
	rolledBack bool
	committed  bool
}

func (c *registrationConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return c, nil
}
func (c *registrationConn) Commit() error   { c.committed = true; return nil }
func (c *registrationConn) Rollback() error { c.rolledBack = true; return nil }

func (c *registrationConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	return c.exec(query)
}

type meetingIDRows struct{ done bool }

func (*meetingIDRows) Columns() []string { return []string{"id"} }
func (*meetingIDRows) Close() error      { return nil }
func (r *meetingIDRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = int64(17)
	return nil
}

func TestRegistrationRollsBackOnTaskFailure(t *testing.T) {
	failure := errors.New("создание задачи прервано")
	meetingInserted := false
	conn := &registrationConn{}
	conn.query = func(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
		if !strings.HasPrefix(strings.TrimSpace(query), "INSERT INTO meetings ") {
			return nil, fmt.Errorf("ожидалась вставка встречи: %s", query)
		}
		meetingInserted = true
		return &meetingIDRows{}, nil
	}
	conn.exec = func(query string) (driver.Result, error) {
		if !strings.HasPrefix(strings.TrimSpace(query), "INSERT INTO processing_tasks ") {
			return nil, fmt.Errorf("ожидалась вставка задачи: %s", query)
		}
		return nil, failure
	}
	db := sql.OpenDB(connectorFunc(func(context.Context) (driver.Conn, error) { return conn, nil }))
	defer db.Close()
	id, err := NewMetadataStore(db).Register(context.Background(), storage.RecordingRegistration{
		Namespace: "test", OwnerID: 1, DeliveryKey: "event", Format: "wav", Size: 42,
	})
	if id != 0 || !errors.Is(err, failure) || !meetingInserted || !conn.rolledBack || conn.committed {
		t.Fatalf("встреча=%d, ошибка=%v, вставка=%t, откат=%t, фиксация=%t",
			id, err, meetingInserted, conn.rolledBack, conn.committed)
	}
}

type matchingMeetingRows struct{ userRows }

func (*matchingMeetingRows) Columns() []string { return []string{"id", "matches"} }

func TestRepeatRegistrationPreservesTask(t *testing.T) {
	const existingID int64 = 83
	conn := &registrationConn{}
	queries := 0
	conn.query = func(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
		queries++
		query = strings.Join(strings.Fields(query), " ")
		switch {
		case queries == 1 && strings.HasPrefix(query, "INSERT INTO meetings ") &&
			strings.HasSuffix(query, "ON CONFLICT (owner_id, delivery_hash) DO NOTHING RETURNING id"):
			return &meetingIDRows{done: true}, nil
		case queries == 2 && strings.HasPrefix(query, "SELECT id, ") && strings.Contains(query, " FROM meetings WHERE "):
			return &matchingMeetingRows{userRows{row: []driver.Value{existingID, true}}}, nil
		default:
			return nil, fmt.Errorf("неожиданный запрос при повторной доставке: %s", query)
		}
	}
	conn.exec = func(query string) (driver.Result, error) {
		t.Errorf("повторная доставка вызвала запись: %s", query)
		return driver.RowsAffected(1), nil
	}
	db := sql.OpenDB(connectorFunc(func(context.Context) (driver.Conn, error) { return conn, nil }))
	defer db.Close()
	id, err := NewMetadataStore(db).Register(context.Background(), storage.RecordingRegistration{
		Namespace: "test", OwnerID: 1, DeliveryKey: "event", Format: "wav", Size: 42,
	})
	if err != nil || id != existingID || queries != 2 || !conn.committed {
		t.Fatalf("встреча=%d, ошибка=%v, запросов=%d, фиксация=%t", id, err, queries, conn.committed)
	}
}
