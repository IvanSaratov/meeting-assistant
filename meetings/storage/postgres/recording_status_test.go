package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

type statusRows struct{ userRows }

func (*statusRows) Columns() []string {
	return []string{"id", "state", "created_at", "state_changed_at", "error_message"}
}

func TestPostgresMeetingStatus(t *testing.T) {
	const meetingID, ownerID int64 = 41, 12
	const namespace = "team"
	created := time.Unix(1000, 0).UTC()
	changed := created.Add(time.Minute)
	read := func(t *testing.T, row []driver.Value, queryErr error) (storage.StatusRecord, error) {
		t.Helper()
		const wantQuery = `SELECT m.id, t.state, m.created_at, t.state_changed_at, t.error_message
			FROM meetings m JOIN processing_tasks t ON t.meeting_id = m.id
			WHERE m.id = $1 AND m.owner_id = $2 AND m.namespace = $3`
		normalize := func(s string) string {
			s = strings.Join(strings.Fields(strings.ToLower(s)), " ")
			return strings.ReplaceAll(strings.TrimSuffix(s, ";"), " as ", " ")
		}
		type contextKey struct{}
		ctx := context.WithValue(context.Background(), contextKey{}, t.Name())
		var calls int
		conn := &userQueryConn{query: func(sqlCtx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
			calls++
			if normalize(query) != normalize(wantQuery) {
				t.Fatalf("запрос статуса: %s", query)
			}
			if len(args) != 3 || args[0].Value != meetingID || args[1].Value != ownerID || args[2].Value != namespace {
				t.Fatalf("область поиска: %v", args)
			}
			if sqlCtx.Value(contextKey{}) != t.Name() {
				t.Fatal("контекст вызова не дошёл до запроса")
			}
			if queryErr != nil {
				return nil, queryErr
			}
			return &statusRows{userRows{row: row}}, nil
		}}
		db := sql.OpenDB(connectorFunc(func(context.Context) (driver.Conn, error) { return conn, nil }))
		defer db.Close()
		rec, err := NewMetadataStore(db).Status(ctx, namespace, ownerID, meetingID)
		if calls != 1 {
			t.Fatalf("ожидался один запрос, получено %d", calls)
		}
		return rec, err
	}

	for _, tc := range []struct {
		name, state string
		changedAt   driver.Value
		message     driver.Value
		wantTime    time.Time
		wantMessage string
	}{
		{"created", "created", created, nil, created, ""},
		{"processing", "processing", changed, "старая ошибка", changed, ""},
		{"transcribed", "transcribed", changed, nil, changed, ""},
		{"summarized", "summarized", changed, nil, changed, ""},
		{"completed", "completed", changed, nil, changed, ""},
		{"failed", "failed", changed, "Сбой распознавания", changed, "Сбой распознавания"},
		{"legacy_processing", "processing", nil, nil, time.Time{}, ""},
		{"legacy_failed", "failed", nil, nil, time.Time{}, "Причина сбоя не была сохранена"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := read(t, []driver.Value{meetingID, tc.state, created, tc.changedAt, tc.message}, nil)
			want := storage.StatusRecord{
				MeetingID: meetingID, State: tc.state, CreatedAt: created,
				StateChangedAt: tc.wantTime, ErrorMessage: tc.wantMessage,
			}
			if err != nil || got != want {
				t.Fatalf("получено %+v, ошибка %v; ожидалось %+v", got, err, want)
			}
		})
	}

	failure := errors.New("ошибка драйвера")
	for _, tc := range []struct {
		name     string
		queryErr error
		wantErr  error
	}{
		{"no_rows", nil, storage.ErrMeetingNotFound},
		{"query_error", failure, failure},
		{"canceled", context.Canceled, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := read(t, nil, tc.queryErr)
			if !errors.Is(err, tc.wantErr) || got != (storage.StatusRecord{}) {
				t.Fatalf("получено %+v, ошибка %v; ожидалось %v", got, err, tc.wantErr)
			}
		})
	}
	t.Run("scan_error", func(t *testing.T) {
		got, err := read(t, []driver.Value{meetingID, "processing", "повреждённая дата", nil, nil}, nil)
		if err == nil || errors.Is(err, storage.ErrMeetingNotFound) || got != (storage.StatusRecord{}) {
			t.Fatalf("при ошибке чтения получено %+v, %v", got, err)
		}
	})
}
