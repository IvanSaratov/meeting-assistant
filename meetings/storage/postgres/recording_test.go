package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"reflect"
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

const insertMeeting = `INSERT INTO meetings (owner_id, delivery_hash, original_key, sha256, size_bytes, format)
    VALUES ($1, $2, $3, $4, $5, $6)
    ON CONFLICT (owner_id, delivery_hash) DO NOTHING RETURNING id`

func testRegistration() storage.RecordingRegistration {
	return storage.RecordingRegistration{
		OwnerID: 1, DeliveryKey: " событие\x00 ", Format: "wav", Size: 42,
		Key: storage.FileKey{1, 2}, SHA256: [sha256.Size]byte{3, 4},
	}
}

func checkRegistrationQuery(t *testing.T, query, wantQuery string, args []driver.NamedValue, r storage.RecordingRegistration) {
	t.Helper()
	if strings.Join(strings.Fields(query), " ") != strings.Join(strings.Fields(wantQuery), " ") {
		t.Errorf("запрос регистрации: %s", query)
	}
	hash := sha256.Sum256([]byte(r.DeliveryKey))
	want := []driver.Value{r.OwnerID, hash[:], r.Key[:], r.SHA256[:], r.Size}
	if wantQuery == insertMeeting {
		want = append(want, r.Format)
	}
	got := make([]driver.Value, len(args))
	for i, arg := range args {
		got[i] = arg.Value
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("параметры запроса: %v, ожидались %v", got, want)
	}
}

func TestRegistrationCreatesMeetingAndTask(t *testing.T) {
	const insertTask = "INSERT INTO processing_tasks (meeting_id, state) VALUES ($1, $2)"
	for _, tc := range []struct {
		name    string
		taskErr error
		wantID  int64
	}{
		{"created_before_worker_starts", nil, 17},
		{"rollback_on_task_failure", errors.New("task creation interrupted"), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			meetings, tasks := 0, 0
			conn := &registrationConn{}
			r := testRegistration()
			conn.query = func(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
				checkRegistrationQuery(t, query, insertMeeting, args, r)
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
			id, err := NewMetadataStore(db).Register(context.Background(), r)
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
	const find = `SELECT id, original_key = $3 AND sha256 = $4 AND size_bytes = $5
        FROM meetings WHERE owner_id = $1 AND delivery_hash = $2`
	for _, tc := range []struct {
		name    string
		matches bool
		wantID  int64
		wantErr error
	}{
		{"same_original", true, existingID, nil},
		{"different_original", false, 0, storage.ErrFileConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := &registrationConn{}
			r := testRegistration()
			queries := 0
			conn.query = func(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
				queries++
				switch queries {
				case 1:
					checkRegistrationQuery(t, query, insertMeeting, args, r)
					return &meetingIDRows{done: true}, nil
				case 2:
					checkRegistrationQuery(t, query, find, args, r)
					return &matchingMeetingRows{userRows{row: []driver.Value{existingID, tc.matches}}}, nil
				default:
					return nil, fmt.Errorf("лишний запрос при повторной доставке: %s", query)
				}
			}
			conn.exec = func(query string, _ []driver.NamedValue) (driver.Result, error) {
				t.Errorf("повторная доставка вызвала запись: %s", query)
				return driver.RowsAffected(1), nil
			}
			db := sql.OpenDB(connectorFunc(func(context.Context) (driver.Conn, error) { return conn, nil }))
			defer db.Close()
			id, err := NewMetadataStore(db).Register(context.Background(), r)
			if !errors.Is(err, tc.wantErr) || id != tc.wantID || queries != 2 || conn.committed != tc.matches || conn.rolledBack == tc.matches {
				t.Fatalf("встреча=%d, ошибка=%v, запросов=%d, фиксация=%t, откат=%t", id, err, queries, conn.committed, conn.rolledBack)
			}
		})
	}
}

type fileKeyRows struct{ userRows }

func (*fileKeyRows) Columns() []string { return []string{"original_key"} }

func TestFileKeyLookupChecksOwner(t *testing.T) {
	const meetingID, ownerID int64 = 41, 12
	const wantQuery = "SELECT original_key FROM meetings WHERE id = $1 AND owner_id = $2"
	key := storage.FileKey{4, 2}
	for _, tc := range []struct {
		name    string
		owner   int64
		row     []driver.Value
		want    storage.FileKey
		wantErr error
	}{
		{"owner", ownerID, []driver.Value{key[:]}, key, nil},
		{"other_owner", ownerID + 1, nil, storage.FileKey{}, storage.ErrFileNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := &userQueryConn{query: func(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
				if strings.Join(strings.Fields(query), " ") != wantQuery {
					t.Fatalf("запрос ключа: %s", query)
				}
				if len(args) != 2 || args[0].Value != meetingID || args[1].Value != tc.owner {
					t.Fatalf("встреча и владелец: %v", args)
				}
				return &fileKeyRows{userRows{row: tc.row}}, nil
			}}
			db := sql.OpenDB(connectorFunc(func(context.Context) (driver.Conn, error) { return conn, nil }))
			defer db.Close()
			got, err := NewMetadataStore(db).FileKey(context.Background(), tc.owner, meetingID)
			if got != tc.want || !errors.Is(err, tc.wantErr) {
				t.Fatalf("ключ=%v, ошибка=%v", got, err)
			}
		})
	}
}
