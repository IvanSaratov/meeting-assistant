package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

type claimConn struct {
	registrationConn
	inTx      bool
	commitErr error
}

func (c *claimConn) BeginTx(_ context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if opts.Isolation != driver.IsolationLevel(sql.LevelReadCommitted) || opts.ReadOnly {
		return nil, fmt.Errorf("неверный режим транзакции: %+v", opts)
	}
	c.inTx = true
	return c, nil
}

func (c *claimConn) Commit() error {
	c.committed = true
	return c.commitErr
}

type claimRows struct{ userRows }

func (*claimRows) Columns() []string { return []string{"meeting_id", "original_key"} }

func TestPostgresClaim(t *testing.T) {
	const namespace = "team-west"
	task := worker.Task{MeetingID: 73, FileKey: storage.FileKey{0: 0x11, 31: 0xff}}
	valid := []driver.Value{task.MeetingID, task.FileKey[:]}
	failure := errors.New("ошибка драйвера")
	for _, tc := range []struct {
		name                string
		row                 []driver.Value
		queryErr, commitErr error
		badRow              bool
	}{
		{name: "claimed", row: valid},
		{name: "empty"},
		{name: "query_error", queryErr: failure},
		{name: "canceled", queryErr: context.Canceled},
		{name: "invalid_meeting_id", row: []driver.Value{"?", task.FileKey[:]}, badRow: true},
		{name: "short_key", row: []driver.Value{task.MeetingID, []byte{1}}, badRow: true},
		{name: "long_key", row: []driver.Value{task.MeetingID, make([]byte, len(task.FileKey)+1)}, badRow: true},
		{name: "commit_error", row: valid, commitErr: failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			type contextKey struct{}
			ctx := context.WithValue(context.Background(), contextKey{}, t.Name())
			conn := &claimConn{commitErr: tc.commitErr}
			queries := 0
			conn.query = func(sqlCtx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
				queries++
				if !conn.inTx || conn.committed || conn.rolledBack {
					t.Error("выбор задачи выполнен вне транзакции")
				}
				if sqlCtx.Value(contextKey{}) != t.Name() {
					t.Error("контекст не дошёл до запроса")
				}
				if len(args) != 3 || args[0].Value != namespace || args[1].Value != "created" || args[2].Value != "processing" {
					t.Errorf("неверные область и переход состояния: %v", args)
				}
				query = strings.Join(strings.Fields(strings.ToLower(query)), " ")
				query = strings.ReplaceAll(query, " as ", " ")
				for _, fragment := range []string{
					"from processing_tasks t join meetings m on m.id = t.meeting_id",
					"where m.namespace = $1 and t.state = $2",
					"order by t.created_at, t.meeting_id limit 1",
					"for update of t skip locked",
					"update processing_tasks t set state = $3 from candidate",
					"where t.meeting_id = candidate.meeting_id",
					"returning t.meeting_id, candidate.original_key",
				} {
					if !strings.Contains(query, fragment) {
						t.Errorf("в запросе отсутствует %q: %s", fragment, query)
					}
				}
				if tc.queryErr != nil {
					return nil, tc.queryErr
				}
				return &claimRows{userRows{row: tc.row}}, nil
			}
			db := sql.OpenDB(connectorFunc(func(context.Context) (driver.Conn, error) {
				if conn.inTx {
					return nil, errors.New("вместо открытой транзакции запрошено второе соединение")
				}
				return conn, nil
			}))
			defer db.Close()
			got, ok, err := NewMetadataStore(db).Claim(ctx, namespace)
			wantCommit := tc.row != nil && !tc.badRow && tc.queryErr == nil
			wantOK := wantCommit && tc.commitErr == nil
			wantTask := worker.Task{}
			if wantOK {
				wantTask = task
			}
			if ok != wantOK || got != wantTask {
				t.Errorf("получено %+v, ok=%t; ожидалось %+v, ok=%t", got, ok, wantTask, wantOK)
			}
			wantErr := tc.queryErr
			if tc.commitErr != nil {
				wantErr = tc.commitErr
			}
			if (tc.badRow && err == nil) || (!tc.badRow && !errors.Is(err, wantErr)) {
				t.Errorf("неожиданная ошибка: %v", err)
			}
			if queries != 1 || conn.committed != wantCommit || conn.rolledBack == wantCommit {
				t.Errorf("запросов=%d, фиксация=%t, откат=%t", queries, conn.committed, conn.rolledBack)
			}
		})
	}
}
