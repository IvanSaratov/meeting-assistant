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
	"github.com/lib/pq"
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
	failure := errors.New("private database parameters")
	mock.ExpectExec("UPDATE processing_tasks").WillReturnError(failure)
	if err := store.Retry(ctx, task); !errors.Is(err, failure) || !strings.Contains(output.String(), `"level":"ERROR"`) ||
		!strings.Contains(output.String(), `"action":"retry"`) || strings.Contains(output.String(), "private") {
		t.Fatal("expected a safe database error event")
	}
}

func TestEnqueueConcurrentRequests(t *testing.T) {
	db := testDB(t)
	store := NewMetadataStore(db)
	meetingID := register(t, store, storage.RecordingRegistration{Key: storage.FileKey{1}, Size: 1})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	taskID := concurrentResult(t, func() (int64, error) {
		return store.Enqueue(ctx, meetingID, worker.OperationTranscribe)
	})
	if taskID <= 0 {
		t.Fatalf("invalid task ID %d", taskID)
	}
	var count, matching int
	err := db.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (
		WHERE id = $1 AND meeting_id = $2 AND operation = 'transcribe' AND state = 'created'
	) FROM processing_tasks`, taskID, meetingID).Scan(&count, &matching)
	if err != nil || count != 1 || matching != 1 {
		t.Fatalf("got %d tasks, %d matching task %d, error %v", count, matching, taskID, err)
	}
	task, ok, err := store.Claim(ctx)
	want := worker.Task{ID: taskID, MeetingID: meetingID, Operation: worker.OperationTranscribe, Attempt: 1}
	if err != nil || !ok || task != want {
		t.Fatalf("Claim after Enqueue returned %+v, %t, %v; want %+v", task, ok, err, want)
	}
	if _, ok, err := store.Claim(ctx); err != nil || ok {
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

func TestEnqueue(t *testing.T) {
	db, mock := mockDatabase(t)
	store := NewMetadataStore(db)
	mock.ExpectQuery("INSERT INTO processing_tasks").WithArgs(42, "summarize", "created").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(73))
	if id, err := store.Enqueue(t.Context(), 42, worker.OperationSummarize); err != nil || id != 73 {
		t.Fatalf("Enqueue returned %d, %v; want task 73", id, err)
	}
	mock.ExpectQuery("INSERT INTO processing_tasks").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery("SELECT id, state").WillReturnRows(sqlmock.NewRows([]string{"id", "state"}).AddRow(73, "summarized"))
	if id, err := store.Enqueue(t.Context(), 42, worker.OperationSummarize); id != 0 || !errors.Is(err, worker.ErrTaskCompleted) {
		t.Fatalf("completed summary returned %d, %v", id, err)
	}
	if id, err := store.Enqueue(t.Context(), 42, "unknown"); id != 0 || !errors.Is(err, worker.ErrInvalidOperation) {
		t.Fatalf("unknown operation returned %d, %v", id, err)
	}
}

func TestEnqueueDiscardsUnconfirmedTaskID(t *testing.T) {
	db, mock := mockDatabase(t)
	store := NewMetadataStore(db)
	checkFailure := func(want error) {
		t.Helper()
		id, err := store.Enqueue(t.Context(), 42, worker.OperationTranscribe)
		if id != 0 || !errors.Is(err, want) {
			t.Fatalf("Enqueue returned %d, %v; want 0, %v", id, err, want)
		}
	}
	writeErr := errors.New("task insert not confirmed")
	mock.ExpectQuery("INSERT INTO processing_tasks").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(73).CloseError(writeErr))
	checkFailure(writeErr)

	readErr := errors.New("task lookup failed")
	mock.ExpectQuery("INSERT INTO processing_tasks").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery("SELECT id, state").WillReturnError(readErr)
	checkFailure(readErr)
}

func expectInterruption(mock sqlmock.Sqlmock) *sqlmock.ExpectedQuery {
	mock.ExpectBegin()
	mock.ExpectExec("LOCK TABLE processing_tasks").WillReturnResult(sqlmock.NewResult(0, 0))
	return mock.ExpectQuery("UPDATE processing_tasks").WithArgs("Обработка прервана")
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
	expectInterruption(mock).WillReturnRows(rows)
	mock.ExpectRollback()
	err := NewMetadataStore(db).FailInterruptedTasks(context.Background())
	if !errors.Is(err, failure) || strings.Contains(output.String(), "task state changed") ||
		strings.Contains(output.String(), "private") || !strings.Contains(output.String(), "database operation failed") {
		t.Fatal("expected only a sanitized error on incomplete update")
	}
}

func TestFailInterruptedTasks(t *testing.T) {
	db, mock := mockDatabase(t)
	store := NewMetadataStore(db)
	rows := sqlmock.NewRows([]string{"id", "meeting_id", "operation", "attempt"}).AddRow(1, 42, "transcribe", 1)
	expectInterruption(mock).WillReturnRows(rows)
	mock.ExpectCommit()
	if err := store.FailInterruptedTasks(t.Context()); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("commit failed")
	expectInterruption(mock).WillReturnRows(sqlmock.NewRows([]string{"id", "meeting_id", "operation", "attempt"}))
	mock.ExpectCommit().WillReturnError(failure)
	if err := store.FailInterruptedTasks(t.Context()); !errors.Is(err, failure) {
		t.Fatalf("expected database error, got %v", err)
	}
}

func TestRecoveryWaitsForClaim(t *testing.T) {
	for _, tc := range []struct {
		name    string
		commit  bool
		state   string
		attempt int64
	}{
		{"committed", true, "failed", 1},
		{"rolled back", false, "created", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := testDB(t)
			store := NewMetadataStore(db)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			id := register(t, store, storage.RecordingRegistration{Key: storage.FileKey{1}, Size: 1})
			taskID := insertCreatedTask(t, db, id, "transcribe")
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err := tx.ExecContext(ctx, "UPDATE processing_tasks SET state = 'processing', attempt = 1 WHERE id = $1", taskID); err != nil {
				t.Fatal(err)
			}

			done := make(chan error, 1)
			go func() { done <- store.FailInterruptedTasks(ctx) }()
			// Завершаем выдачу задачи, только когда сверка уже ждёт её транзакцию.
			for {
				var waiting bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM pg_locks
					WHERE relation = 'processing_tasks'::regclass AND NOT granted)`).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				if waiting {
					break
				}
				select {
				case err := <-done:
					t.Fatalf("recovery finished before claim: %v", err)
				case <-time.After(5 * time.Millisecond):
				}
			}
			if tc.commit {
				err = tx.Commit()
			} else {
				err = tx.Rollback()
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			record, err := store.Status(ctx, id)
			if err != nil || record.Transcription.State != tc.state || record.Transcription.Attempt != tc.attempt {
				t.Fatalf("after recovery: %+v, %v", record.Transcription, err)
			}
		})
	}
}

func TestRecoveryServerTimeout(t *testing.T) {
	db, mock := mockDatabase(t)
	store := NewMetadataStore(db)
	for _, code := range []pq.ErrorCode{"55P03", "57014"} {
		failure := &pq.Error{Code: code}
		mock.ExpectBegin()
		mock.ExpectExec("LOCK TABLE processing_tasks").WillReturnError(failure)
		mock.ExpectRollback()
		err := store.FailInterruptedTasks(t.Context())
		if !errors.Is(err, storage.ErrDatabaseUnavailable) || !errors.Is(err, failure) {
			t.Errorf("SQLSTATE %s: expected retryable recovery error, got %v", code, err)
		}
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

func TestFinishTask(t *testing.T) {
	const activeAttempt = `attempt = \$4 AND state = 'processing'`
	ctx := context.Background()
	db, mock := mockDatabase(t)
	store := NewMetadataStore(db)
	task := worker.Task{ID: 73, MeetingID: 42, Operation: worker.OperationSummarize, Attempt: 2}
	result := storage.TaskResult{Key: storage.FileKey{1}, Description: "Итог", DescriptionLimit: 160}
	mock.ExpectExec(activeAttempt).
		WithArgs(task.ID, task.MeetingID, task.Operation, task.Attempt, "summarized", result.Key[:], "Итог", 160, "").
		WillReturnResult(sqlmock.NewResult(0, 1))
	if err := store.CompleteTask(ctx, task, result); err != nil {
		t.Fatal(err)
	}
	task.Operation = worker.OperationTranscribe
	dbErr := errors.New("update failed")
	mock.ExpectExec(activeAttempt).
		WithArgs(task.ID, task.MeetingID, task.Operation, task.Attempt, "transcribed", result.Key[:], "Итог", 160, "").
		WillReturnError(dbErr)
	if err := store.CompleteTask(ctx, task, result); !errors.Is(err, dbErr) {
		t.Fatalf("database error: got %v, want %v", err, dbErr)
	}
}
