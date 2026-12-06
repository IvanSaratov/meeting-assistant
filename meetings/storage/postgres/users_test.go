package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings"
)

type userQueryConn struct {
	stubConn
	query func(context.Context, string, []driver.NamedValue) (driver.Rows, error)
}

func (c *userQueryConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return c.query(ctx, query, args)
}

type userRows struct{ row []driver.Value }

func (*userRows) Columns() []string { return []string{"id", "source", "external_id", "created_at"} }
func (*userRows) Close() error      { return nil }
func (r *userRows) Next(dest []driver.Value) error {
	if r.row == nil {
		return io.EOF
	}
	copy(dest, r.row)
	r.row = nil
	return nil
}

func TestGetOrCreateUserQueries(t *testing.T) {
	const insert = `INSERT INTO users (source, external_id) VALUES ($1, $2)
		ON CONFLICT (source, external_id) DO NOTHING RETURNING id, source, external_id, created_at`
	const selectUser = `SELECT id, source, external_id, created_at FROM users WHERE source = $1 AND external_id = $2`
	normalize := func(query string) string {
		return strings.TrimSuffix(strings.Join(strings.Fields(strings.ToLower(query)), " "), ";")
	}
	identity := meetings.Identity{Source: "telegram", ExternalID: "0042"}
	want := meetings.User{ID: 17, Identity: identity, CreatedAt: time.Unix(1234, 0).UTC()}
	row := []driver.Value{want.ID, identity.Source, identity.ExternalID, want.CreatedAt}
	failure := errors.New("хранилище недоступно")
	type reply struct {
		query string
		row   []driver.Value
		err   error
	}
	for _, tc := range []struct {
		name    string
		replies []reply
		wantErr error
	}{
		{"insert", []reply{{query: insert, row: row}}, nil},
		{"conflict", []reply{{query: insert}, {query: selectUser, row: row}}, nil},
		{"insert_error", []reply{{query: insert, err: failure}}, failure},
		{"canceled", []reply{{query: insert, err: context.Canceled}}, context.Canceled},
		{"select_error", []reply{{query: insert}, {query: selectUser, err: failure}}, failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			type contextKey struct{}
			ctx := context.WithValue(context.Background(), contextKey{}, t.Name())
			calls := 0
			conn := &userQueryConn{query: func(sqlCtx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
				if calls >= len(tc.replies) {
					t.Fatalf("лишний запрос: %s", query)
				}
				next := tc.replies[calls]
				calls++
				if normalize(query) != normalize(next.query) {
					t.Fatalf("запрос %d: получили %q, ожидали %q", calls, query, next.query)
				}
				if len(args) != 2 || args[0].Value != identity.Source || args[1].Value != identity.ExternalID {
					t.Fatalf("неверные параметры запроса: %v", args)
				}
				if sqlCtx.Value(contextKey{}) != t.Name() {
					t.Fatal("контекст вызова не дошёл до запроса")
				}
				if next.err != nil {
					return nil, next.err
				}
				return &userRows{row: next.row}, nil
			}}
			db := sql.OpenDB(connectorFunc(func(context.Context) (driver.Conn, error) { return conn, nil }))
			defer db.Close()
			got, err := meetings.NewService(NewUserStore(db)).GetOrCreateUser(ctx, identity)
			if calls != len(tc.replies) || !errors.Is(err, tc.wantErr) {
				t.Fatalf("вызвано запросов %d из %d, ошибка: %v", calls, len(tc.replies), err)
			}
			if err == nil && got != want {
				t.Fatalf("получили %+v, ожидали %+v", got, want)
			}
		})
	}
}
