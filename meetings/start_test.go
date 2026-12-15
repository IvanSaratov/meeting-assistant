package meetings_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

type startQueue struct {
	worker.TaskQueue
	enqueue func(int64, worker.Operation) (int64, error)
}

func (q startQueue) Enqueue(_ context.Context, id int64, op worker.Operation) (int64, error) {
	return q.enqueue(id, op)
}

func testSummary(context.Context, io.Reader) (string, error) {
	return "Выжимка", nil
}

func TestStart(t *testing.T) {
	const id = 42
	original, transcript, summary := storage.FileKey{1}, storage.FileKey{2}, storage.FileKey{3}
	uploaded := storage.StatusRecord{MeetingID: id, OriginalKey: original}
	transcribed := uploaded
	transcribed.Transcription = storage.OperationRecord{TaskID: 73, State: "transcribed", ResultKey: transcript}
	completed := transcribed
	completed.Summary = storage.OperationRecord{TaskID: 74, State: "summarized", ResultKey: summary}
	active := storage.StatusRecord{Transcription: storage.OperationRecord{TaskID: 73, State: "processing"}}
	queued := transcribed
	queued.Summary = storage.OperationRecord{TaskID: 74, State: "created"}
	failed := transcribed
	failed.Summary = storage.OperationRecord{TaskID: 74, State: "failed"}
	const text = "Текст встречи.\nПоследняя строка.\n"
	const brief = "Выжимка."
	files := memoryFiles{original: []byte("audio"), transcript: []byte(text), summary: []byte(brief)}
	disabled := meetings.RecordingConfig{}
	withSpeech := meetings.RecordingConfig{Speech: speech.TestClient{}}
	withSummary := meetings.RecordingConfig{Summarize: testSummary}
	for _, tc := range []struct {
		name      string
		op        worker.Operation
		status    storage.StatusRecord
		files     memoryFiles
		config    meetings.RecordingConfig
		wantCalls int
		want      meetings.StartResult
		wantErr   error
	}{
		{"new transcription", "transcribe", uploaded, files, withSpeech, 1, meetings.StartResult{TaskID: 75}, nil},
		{"new summary", "summarize", transcribed, files, withSummary, 1, meetings.StartResult{TaskID: 75}, nil},
		{"transcribing", "transcribe", active, nil, disabled, 0, meetings.StartResult{TaskID: 73}, nil},
		{"summary queued", "summarize", queued, nil, disabled, 0, meetings.StartResult{TaskID: 74}, nil},
		{"saved transcript", "transcribe", completed, files, disabled, 0, meetings.StartResult{Text: text}, nil},
		{"saved summary", "summarize", completed, files, disabled, 0, meetings.StartResult{Text: brief}, nil},
		{"missing transcript", "summarize", uploaded, files, withSummary, 0, meetings.StartResult{}, meetings.ErrTranscriptionNotReady},
		{"unfinished transcript", "summarize", active, files, withSummary, 0, meetings.StartResult{}, meetings.ErrTranscriptionNotReady},
		{"failed summary", "summarize", failed, files, withSummary, 0, meetings.StartResult{}, worker.ErrTaskFailed},
		{"speech disabled", "transcribe", uploaded, nil, withSummary, 0, meetings.StartResult{}, meetings.ErrProviderDisabled},
		{"LLM disabled", "summarize", transcribed, nil, withSpeech, 0, meetings.StartResult{}, meetings.ErrProviderDisabled},
		{"missing audio", "transcribe", uploaded, nil, withSpeech, 0, meetings.StartResult{}, storage.ErrFileNotFound},
		{"missing input text", "summarize", transcribed, memoryFiles{original: {}}, withSummary, 0, meetings.StartResult{}, storage.ErrFileNotFound},
		{"missing saved result", "transcribe", transcribed, nil, withSpeech, 0, meetings.StartResult{}, storage.ErrFileNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metadata := statusMetadata{read: func(_ context.Context, meetingID int64) (storage.StatusRecord, error) {
				if meetingID != id {
					t.Fatalf("read meeting %d, want %d", meetingID, id)
				}
				return tc.status, nil
			}}
			calls := 0
			queue := startQueue{enqueue: func(meetingID int64, op worker.Operation) (int64, error) {
				calls++
				if meetingID != id || op != tc.op {
					t.Fatalf("Enqueue(%d, %s), want (%d, %s)", meetingID, op, id, tc.op)
				}
				return 75, nil
			}}
			cfg := tc.config
			cfg.Metadata, cfg.Files, cfg.Queue = metadata, tc.files, queue
			service := recordingService(t, cfg)
			got, err := service.Start(context.Background(), id, tc.op)
			if got != tc.want || !errors.Is(err, tc.wantErr) || calls != tc.wantCalls {
				t.Fatalf("got %+v, %v, %d calls; want %+v, %v, %d calls", got, err, calls, tc.want, tc.wantErr, tc.wantCalls)
			}
		})
	}
}

func TestStartWhenAnotherRequestFinishesBeforeEnqueue(t *testing.T) {
	original, transcript := storage.FileKey{1}, storage.FileKey{2}
	status := storage.StatusRecord{MeetingID: 42, OriginalKey: original}
	metadata := statusMetadata{read: func(context.Context, int64) (storage.StatusRecord, error) {
		return status, nil
	}}
	calls := 0
	queue := startQueue{enqueue: func(int64, worker.Operation) (int64, error) {
		calls++
		status.Transcription = storage.OperationRecord{TaskID: 73, State: "transcribed", ResultKey: transcript}
		return 0, fmt.Errorf("enqueue: %w", worker.ErrTaskCompleted)
	}}
	service := recordingService(t, meetings.RecordingConfig{
		Files:    memoryFiles{original: []byte("audio"), transcript: []byte("готово")},
		Metadata: metadata, Queue: queue, Speech: speech.TestClient{},
	})
	got, err := service.Start(context.Background(), 42, worker.OperationTranscribe)
	if err != nil || got != (meetings.StartResult{Text: "готово"}) || calls != 1 {
		t.Fatalf("got %+v, %v, %d calls; want saved text and one enqueue attempt", got, err, calls)
	}
}

func TestStartErrors(t *testing.T) {
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	queueErr := errors.New("queue unavailable")
	key := storage.FileKey{1}
	cfg := meetings.RecordingConfig{
		Files: memoryFiles{key: []byte("audio")}, Speech: speech.TestClient{},
		Metadata: statusMetadata{read: func(_ context.Context, id int64) (storage.StatusRecord, error) {
			if id != 42 {
				return storage.StatusRecord{}, storage.ErrMeetingNotFound
			}
			return storage.StatusRecord{MeetingID: id, OriginalKey: key}, nil
		}},
	}
	if _, err := meetings.NewRecordingService(cfg); err == nil {
		t.Fatal("enabled processing without a queue")
	}
	cfg.Queue = startQueue{enqueue: func(int64, worker.Operation) (int64, error) {
		return 73, queueErr
	}}
	service := recordingService(t, cfg)
	for _, tc := range []struct {
		ctx  context.Context
		id   int64
		op   worker.Operation
		want error
	}{
		{canceled, 42, "transcribe", context.Canceled},
		{ctx, 42, "unknown", worker.ErrInvalidOperation},
		{ctx, 43, "transcribe", storage.ErrMeetingNotFound},
		{ctx, 42, "transcribe", queueErr},
	} {
		got, err := service.Start(tc.ctx, tc.id, tc.op)
		if got != (meetings.StartResult{}) || !errors.Is(err, tc.want) {
			t.Errorf("got %+v, %v; want no result and %v", got, err, tc.want)
		}
	}
}

type interruptedResult struct {
	storage.FileStore
}

func (interruptedResult) Open(context.Context, storage.FileKey) (io.ReadCloser, error) {
	return io.NopCloser(io.MultiReader(strings.NewReader("начало"), iotest.ErrReader(io.ErrUnexpectedEOF))), nil
}

func TestStartDiscardsPartialText(t *testing.T) {
	metadata := statusMetadata{read: func(context.Context, int64) (storage.StatusRecord, error) {
		return storage.StatusRecord{Transcription: storage.OperationRecord{State: "transcribed", ResultKey: storage.FileKey{1}}}, nil
	}}
	service := recordingService(t, meetings.RecordingConfig{Metadata: metadata, Files: interruptedResult{}})
	got, err := service.Start(context.Background(), 42, worker.OperationTranscribe)
	if !errors.Is(err, io.ErrUnexpectedEOF) || got != (meetings.StartResult{}) {
		t.Fatalf("got %+v, %v; want no text and unexpected EOF", got, err)
	}
}
