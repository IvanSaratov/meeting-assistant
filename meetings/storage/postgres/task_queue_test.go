package postgres

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

func TestQueueLogsConfirmedChangesAndDatabaseErrors(t *testing.T) {
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	db, mock := mockDatabase(t)
	store := NewMetadataStore(db)
	task := worker.Task{ID: 73, MeetingID: 42, Operation: worker.OperationSummarize, Attempt: 2}
	ctx := context.Background()
	mock.ExpectExec("UPDATE processing_tasks").WillReturnResult(sqlmock.NewResult(0, 0))
	if err := store.FailTask(ctx, task, "private reason"); !errors.Is(err, worker.ErrTaskNotActive) || output.Len() != 0 {
		t.Fatal("stale attempt reported as a change")
	}
	mock.ExpectExec("UPDATE processing_tasks").WillReturnResult(sqlmock.NewResult(0, 1))
	if err := store.FailTask(ctx, task, "private reason"); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"meeting_id":42`, `"task_id":73`, `"attempt":2`, `"operation":"summarize"`, `"state":"failed"`} {
		if !strings.Contains(output.String(), field) {
			t.Errorf("missing %s in state log", field)
		}
	}
	mock.ExpectExec("UPDATE processing_tasks").WillReturnError(errors.New("private database parameters"))
	if err := store.Retry(ctx, task); err == nil || !strings.Contains(output.String(), `"level":"ERROR"`) ||
		!strings.Contains(output.String(), `"action":"retry"`) || strings.Contains(output.String(), "private") {
		t.Fatal("expected a safe database error event")
	}
}

func TestEnqueueConcurrentRequests(t *testing.T) {
	db := testDB(t)
	store := NewMetadataStore(db)
	meetingID := register(t, store, storage.RecordingRegistration{Key: storage.FileKey{1}, Size: 1})
	var queue worker.TaskQueue = store
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	type result struct {
		id  int64
		err error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for range 2 {
		go func() {
			<-start
			id, err := queue.Enqueue(ctx, meetingID, worker.OperationTranscribe)
			results <- result{id, err}
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || first.id <= 0 || first.id != second.id {
		t.Fatalf("concurrent requests returned (%d, %v) and (%d, %v)", first.id, first.err, second.id, second.err)
	}
	var count, matching int
	err := db.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (
		WHERE id = $1 AND meeting_id = $2 AND operation = 'transcribe' AND state = 'created'
	) FROM processing_tasks`, first.id, meetingID).Scan(&count, &matching)
	if err != nil || count != 1 || matching != 1 {
		t.Fatalf("got %d tasks, %d matching task %d, error %v", count, matching, first.id, err)
	}
	task, ok, err := queue.Claim(ctx)
	want := worker.Task{ID: first.id, MeetingID: meetingID, Operation: worker.OperationTranscribe, Attempt: 1}
	if err != nil || !ok || task != want {
		t.Fatalf("Claim after Enqueue returned %+v, %t, %v; want %+v", task, ok, err, want)
	}
	if _, ok, err := queue.Claim(ctx); err != nil || ok {
		t.Fatalf("second Claim: got %t, %v; want an empty queue", ok, err)
	}
}

func TestEnqueueByMeetingAndOperation(t *testing.T) {
	db := testDB(t)
	store := NewMetadataStore(db)
	ctx := context.Background()
	first := register(t, store, storage.RecordingRegistration{Key: storage.FileKey{1}, Size: 1})
	second := register(t, store, storage.RecordingRegistration{Key: storage.FileKey{2}, Size: 1})
	if id, err := store.Enqueue(ctx, second+1, worker.OperationTranscribe); id != 0 || !errors.Is(err, storage.ErrMeetingNotFound) {
		t.Fatalf("unknown meeting: got %d, %v; want ErrMeetingNotFound", id, err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM processing_tasks").Scan(&count); err != nil || count != 0 {
		t.Fatalf("after unknown meeting: got %d tasks, %v; want none", count, err)
	}

	seen := make(map[int64]bool)
	for _, tc := range []struct {
		meetingID int64
		operation worker.Operation
	}{
		{first, worker.OperationTranscribe},
		{first, worker.OperationSummarize},
		{second, worker.OperationTranscribe},
	} {
		id, err := store.Enqueue(ctx, tc.meetingID, tc.operation)
		if err != nil || id <= 0 || seen[id] {
			t.Fatalf("Enqueue(%d, %s) returned %d, %v; want a new task", tc.meetingID, tc.operation, id, err)
		}
		seen[id] = true
		again, err := store.Enqueue(ctx, tc.meetingID, tc.operation)
		if err != nil || again != id {
			t.Fatalf("repeat Enqueue(%d, %s) returned %d, %v; want %d", tc.meetingID, tc.operation, again, err, id)
		}
	}
}

func TestEnqueuePreservesExistingTask(t *testing.T) {
	db := testDB(t)
	store := NewMetadataStore(db)
	ctx := context.Background()
	id := register(t, store, storage.RecordingRegistration{Key: storage.FileKey{1}, Size: 1})
	taskID := insertCreatedTask(t, db, id, "transcribe")
	key := storage.FileKey{2}
	for _, tc := range []struct {
		state   string
		reason  string
		result  []byte
		wantID  int64
		wantErr error
	}{
		{"processing", "", nil, taskID, nil},
		{"failed", "timeout", nil, 0, worker.ErrTaskFailed},
		{"transcribed", "", key[:], 0, worker.ErrTaskCompleted},
	} {
		if _, err := db.Exec(`UPDATE processing_tasks SET state = $1, error_message = $2, result_key = $3
			WHERE id = $4`, tc.state, tc.reason, tc.result, taskID); err != nil {
			t.Fatal(err)
		}
		before, err := store.Status(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		got, err := store.Enqueue(ctx, id, worker.OperationTranscribe)
		if got != tc.wantID || !errors.Is(err, tc.wantErr) {
			t.Errorf("enqueue during %s: got %d, %v; want %d, %v", tc.state, got, err, tc.wantID, tc.wantErr)
		}
		after, err := store.Status(ctx, id)
		if err != nil || after != before {
			t.Fatalf("enqueue changed task: before %+v, after %+v, error %v", before, after, err)
		}
	}
}

func TestEnqueueNewTask(t *testing.T) {
	db, mock := mockDatabase(t)
	mock.ExpectQuery(`INSERT INTO processing_tasks`).WithArgs(42, "summarize", "created").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(73))

	id, err := NewMetadataStore(db).Enqueue(context.Background(), 42, worker.OperationSummarize)
	if err != nil || id != 73 {
		t.Fatalf("Enqueue returned %d, %v; want task 73", id, err)
	}
}

func TestEnqueueWhenNothingInserted(t *testing.T) {
	const taskID int64 = 73
	columns := []string{"id", "state"}
	readErr := errors.New("task lookup failed")
	for _, tc := range []struct {
		name    string
		rows    *sqlmock.Rows
		wantID  int64
		wantErr error
	}{
		{"queued", sqlmock.NewRows(columns).AddRow(taskID, "created"), taskID, nil},
		{"running", sqlmock.NewRows(columns).AddRow(taskID, "processing"), taskID, nil},
		{"ready", sqlmock.NewRows(columns).AddRow(taskID, "summarized"), 0, worker.ErrTaskCompleted},
		{"failed", sqlmock.NewRows(columns).AddRow(taskID, "failed"), 0, worker.ErrTaskFailed},
		{"missing meeting", sqlmock.NewRows(columns), 0, storage.ErrMeetingNotFound},
		{"read failed", nil, 0, readErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := mockDatabase(t)
			mock.ExpectQuery(`INSERT INTO processing_tasks`).WithArgs(42, "summarize", "created").
				WillReturnRows(sqlmock.NewRows([]string{"id"}))
			find := mock.ExpectQuery(`SELECT id, state FROM processing_tasks`).WithArgs(42, "summarize")
			if tc.rows != nil {
				find.WillReturnRows(tc.rows)
			} else {
				find.WillReturnError(readErr)
			}
			id, err := NewMetadataStore(db).Enqueue(context.Background(), 42, worker.OperationSummarize)
			if id != tc.wantID || !errors.Is(err, tc.wantErr) {
				t.Fatalf("Enqueue returned %d, %v; want %d, %v", id, err, tc.wantID, tc.wantErr)
			}
		})
	}
}

func TestEnqueueDiscardsUnconfirmedTaskID(t *testing.T) {
	db, mock := mockDatabase(t)
	writeErr := errors.New("task insert not confirmed")
	mock.ExpectQuery(`INSERT INTO processing_tasks`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(73).CloseError(writeErr))
	id, err := NewMetadataStore(db).Enqueue(context.Background(), 42, worker.OperationTranscribe)
	if id != 0 || !errors.Is(err, writeErr) {
		t.Fatalf("Enqueue returned %d, %v; want 0, %v", id, err, writeErr)
	}
}

func TestEnqueueRejectsInvalidOperation(t *testing.T) {
	db, _ := mockDatabase(t)
	id, err := NewMetadataStore(db).Enqueue(context.Background(), 42, "unknown")
	if id != 0 || !errors.Is(err, worker.ErrInvalidOperation) {
		t.Fatalf("Enqueue returned %d, %v; want ErrInvalidOperation", id, err)
	}
}

func TestInterruptedTasksLogRequiresSuccessfulUpdate(t *testing.T) {
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	db, mock := mockDatabase(t)
	failure := errors.New("private query failure")
	rows := sqlmock.NewRows([]string{"id", "meeting_id", "operation", "attempt"}).
		AddRow(1, 42, "transcribe", 1).AddRow(2, 43, "summarize", 2).RowError(1, failure)
	mock.ExpectQuery("UPDATE processing_tasks").WillReturnRows(rows)
	err := NewMetadataStore(db).FailInterruptedTasks(context.Background())
	if !errors.Is(err, failure) || strings.Contains(output.String(), "task state changed") ||
		strings.Contains(output.String(), "private") || !strings.Contains(output.String(), "database operation failed") {
		t.Fatal("expected only a sanitized error on incomplete update")
	}
}

func TestFailInterruptedTasks(t *testing.T) {
	db, mock := mockDatabase(t)
	store := NewMetadataStore(db)
	const query = `UPDATE processing_tasks SET state = 'failed', error_message = \$1 WHERE state = 'processing' RETURNING id, meeting_id, operation, attempt$`
	dbErr := errors.New("update failed")
	for _, rows := range []int64{0, 2} {
		result := sqlmock.NewRows([]string{"id", "meeting_id", "operation", "attempt"})
		for i := range rows {
			result.AddRow(i+1, 42, "transcribe", 1)
		}
		mock.ExpectQuery(query).WithArgs("Обработка прервана").WillReturnRows(result)
		if err := store.FailInterruptedTasks(context.Background()); err != nil {
			t.Fatalf("recovery with %d interrupted tasks: %v", rows, err)
		}
	}
	mock.ExpectQuery(query).WithArgs("Обработка прервана").WillReturnError(dbErr)
	if err := store.FailInterruptedTasks(context.Background()); !errors.Is(err, dbErr) {
		t.Fatalf("expected database error, got %v", err)
	}
}

func TestRecoveryOnlyChangesProcessingTasks(t *testing.T) {
	ctx := context.Background()
	db := testDB(t)
	store := NewMetadataStore(db)
	service := recordingService(t, db)
	meeting := func(key byte) int64 {
		return register(t, store, storage.RecordingRegistration{Key: storage.FileKey{key}, Size: 1})
	}
	take := func(id int64, op string) worker.Task {
		insertCreatedTask(t, db, id, op)
		return claimTask(t, store)
	}
	complete := func(id int64, op string, text string) {
		t.Helper()
		if err := service.CompleteTask(ctx, take(id, op), text); err != nil {
			t.Fatal(err)
		}
	}
	first := take(meeting(1), "transcribe")
	second := meeting(2)
	complete(second, "transcribe", "Текст встречи")
	take(second, "summarize")
	ready := meeting(3)
	complete(ready, "transcribe", "Другой текст")
	complete(ready, "summarize", "Итог")
	if err := store.FailTask(ctx, take(meeting(4), "transcribe"), "timeout"); err != nil {
		t.Fatal(err)
	}
	queued := insertCreatedTask(t, db, meeting(5), "transcribe")

	checkOperation := func(before, after storage.OperationRecord) {
		t.Helper()
		want := before
		if before.State == "processing" {
			if !after.StateChangedAt.After(before.StateChangedAt) {
				t.Fatalf("missing recovery timestamp for task %d", before.TaskID)
			}
			want.State = "failed"
			want.ErrorMessage = "Обработка прервана"
			want.StateChangedAt = after.StateChangedAt
		}
		if after != want {
			t.Fatalf("after recovery: got %+v, want %+v", after, want)
		}
	}
	for range 2 {
		before, err := store.List(ctx)
		if err != nil || len(before) != 5 {
			t.Fatalf("before recovery: %d meetings, %v", len(before), err)
		}
		if err := store.FailInterruptedTasks(ctx); err != nil {
			t.Fatal(err)
		}
		for _, prev := range before {
			got, err := store.Status(ctx, prev.MeetingID)
			if err != nil {
				t.Fatal(err)
			}
			if got.OriginalKey != prev.OriginalKey {
				t.Fatalf("original changed for meeting %d", prev.MeetingID)
			}
			checkOperation(prev.Transcription, got.Transcription)
			checkOperation(prev.Summary, got.Summary)
		}
	}
	if task := claimTask(t, store); task.ID != queued {
		t.Fatalf("unexpected automatic retry: %+v", task)
	}
	if err := store.Retry(ctx, first); err != nil {
		t.Fatal(err)
	}
	if task := claimTask(t, store); task.ID != first.ID || task.Attempt != first.Attempt+1 {
		t.Fatalf("unexpected manual retry: %+v", task)
	}
}

func TestRetryFailedAttempt(t *testing.T) {
	db, mock := mockDatabase(t)
	store := NewMetadataStore(db)
	task := worker.Task{ID: 73, MeetingID: 42, Operation: worker.OperationSummarize, Attempt: 2}
	dbErr := errors.New("retry failed")
	for _, tc := range []struct {
		rows int64
		want error
	}{
		{1, nil},
		{0, worker.ErrTaskNotActive},
		{0, dbErr},
	} {
		update := mock.ExpectExec(`attempt = \$4 AND state = 'failed'`).
			WithArgs(task.ID, task.MeetingID, task.Operation, task.Attempt)
		if tc.want == dbErr {
			update.WillReturnError(dbErr)
		} else {
			update.WillReturnResult(sqlmock.NewResult(0, tc.rows))
		}
		if err := store.Retry(context.Background(), task); !errors.Is(err, tc.want) {
			t.Fatalf("Retry: got %v, want %v", err, tc.want)
		}
	}
}

func TestFinishTask(t *testing.T) {
	const activeAttempt = `attempt = \$4 AND state = 'processing'`
	ctx := context.Background()
	db, mock := mockDatabase(t)
	store := NewMetadataStore(db)
	task := worker.Task{ID: 73, MeetingID: 42, Operation: worker.OperationSummarize, Attempt: 2}
	key := storage.FileKey{1}
	mock.ExpectExec(activeAttempt).
		WithArgs(task.ID, task.MeetingID, task.Operation, task.Attempt, "summarized", key[:], "").
		WillReturnResult(sqlmock.NewResult(0, 1))
	if err := store.CompleteTask(ctx, task, key); err != nil {
		t.Fatal(err)
	}
	mock.ExpectExec(activeAttempt).
		WithArgs(task.ID, task.MeetingID, task.Operation, task.Attempt, "failed", []byte(nil), "timeout").
		WillReturnResult(sqlmock.NewResult(0, 0))
	if err := store.FailTask(ctx, task, "timeout"); !errors.Is(err, worker.ErrTaskNotActive) {
		t.Fatalf("late failure: got %v, want ErrTaskNotActive", err)
	}

	task.Operation = worker.OperationTranscribe
	dbErr := errors.New("update failed")
	mock.ExpectExec(activeAttempt).
		WithArgs(task.ID, task.MeetingID, task.Operation, task.Attempt, "transcribed", key[:], "").
		WillReturnError(dbErr)
	if err := store.CompleteTask(ctx, task, key); !errors.Is(err, dbErr) {
		t.Fatalf("database error: got %v, want %v", err, dbErr)
	}
}
