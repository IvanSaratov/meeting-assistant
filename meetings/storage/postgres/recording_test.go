package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

type failedTaskConn struct {
	stubConn
	failure         error
	rolledBack      bool
	committed       bool
	meetingInserted bool
}

func (c *failedTaskConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) { return c, nil }
func (c *failedTaskConn) Commit() error                                                { c.committed = true; return nil }
func (c *failedTaskConn) Rollback() error                                              { c.rolledBack = true; return nil }

func (c *failedTaskConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if !strings.HasPrefix(strings.TrimSpace(query), "INSERT INTO meetings ") {
		return nil, errors.New("ожидалась вставка встречи")
	}
	c.meetingInserted = true
	return &meetingIDRows{}, nil
}

func (c *failedTaskConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	if !strings.HasPrefix(strings.TrimSpace(query), "INSERT INTO processing_tasks ") {
		return nil, errors.New("ожидалась вставка задачи")
	}
	return nil, c.failure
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
	conn := &failedTaskConn{failure: errors.New("создание задачи прервано")}
	db := sql.OpenDB(connectorFunc(func(context.Context) (driver.Conn, error) { return conn, nil }))
	defer db.Close()
	id, err := NewMetadataStore(db).Register(context.Background(), storage.RecordingRegistration{
		Namespace: "test", OwnerID: 1, DeliveryKey: "event", Format: "wav", Size: 42,
	})
	if id != 0 || !errors.Is(err, conn.failure) || !conn.meetingInserted || !conn.rolledBack || conn.committed {
		t.Fatalf("встреча=%d, ошибка=%v, вставка=%t, откат=%t, фиксация=%t",
			id, err, conn.meetingInserted, conn.rolledBack, conn.committed)
	}
}
