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
	exec       func(string, []driver.NamedValue) (driver.Result, error)
	rolledBack bool
	committed  bool
}

func (c *registrationConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return c, nil
}
func (c *registrationConn) Commit() error   { c.committed = true; return nil }
func (c *registrationConn) Rollback() error { c.rolledBack = true; return nil }

func (c *registrationConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return c.exec(query, args)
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

func TestRegistrationCreatesMeetingAndTask(t *testing.T) {
	const insertTask = "INSERT INTO processing_tasks (meeting_id, state) VALUES ($1, $2)"
	for _, tc := range []struct {
		name    string
		taskErr error
		wantID  int64
	}{
		{"created_before_worker_starts", nil, 17},
		{"rollback_on_task_failure", errors.New("создание задачи прервано"), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			meetings, tasks := 0, 0
			conn := &registrationConn{}
			conn.query = func(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
				if !strings.HasPrefix(strings.TrimSpace(query), "INSERT INTO meetings ") {
					return nil, fmt.Errorf("ожидалась вставка встречи: %s", query)
				}
				meetings++
				return &meetingIDRows{}, nil
			}
			conn.exec = func(query string, args []driver.NamedValue) (driver.Result, error) {
				if strings.Join(strings.Fields(query), " ") != insertTask {
					return nil, fmt.Errorf("ожидалась вставка задачи: %s", query)
				}
				if len(args) != 2 || args[0].Value != int64(17) || args[1].Value != "created" {
					return nil, fmt.Errorf("ожидалась задача created для встречи 17, получены параметры %v", args)
				}
				tasks++
				return driver.RowsAffected(1), tc.taskErr
			}
			db := sql.OpenDB(connectorFunc(func(context.Context) (driver.Conn, error) { return conn, nil }))
			defer db.Close()
			id, err := NewMetadataStore(db).Register(context.Background(), storage.RecordingRegistration{
				Namespace: "test", OwnerID: 1, DeliveryKey: "event", Format: "wav", Size: 42,
			})
			if id != tc.wantID || !errors.Is(err, tc.taskErr) || meetings != 1 || tasks != 1 {
				t.Fatalf("ID=%d, ошибка=%v, вставок встреч=%d, вставок задач=%d", id, err, meetings, tasks)
			}
			if conn.committed != (tc.taskErr == nil) || conn.rolledBack != (tc.taskErr != nil) {
				t.Fatalf("фиксация=%t, откат=%t", conn.committed, conn.rolledBack)
			}
		})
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
	conn.exec = func(query string, _ []driver.NamedValue) (driver.Result, error) {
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
