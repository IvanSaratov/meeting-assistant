package meetings_test

import (
	"context"
	"errors"
	"testing"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/llm"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

type retryQueue struct {
	worker.TaskQueue
	retry func(worker.Task) error
}

func (q retryQueue) Retry(_ context.Context, task worker.Task) error {
	return q.retry(task)
}

func TestRetryWithoutProviderOrQueue(t *testing.T) {
	key := storage.FileKey{2}
	for _, tc := range []struct {
		summary storage.OperationRecord
		want    meetings.StartResult
		wantErr error
	}{
		{storage.OperationRecord{}, meetings.StartResult{}, meetings.ErrTaskNotStarted},
		{storage.OperationRecord{TaskID: 73, State: "created"}, meetings.StartResult{TaskID: 73}, nil},
		{storage.OperationRecord{TaskID: 73, State: "processing"}, meetings.StartResult{TaskID: 73}, nil},
		{storage.OperationRecord{TaskID: 73, State: "summarized", ResultKey: key}, meetings.StartResult{Text: "выжимка"}, nil},
	} {
		metadata := statusMetadata{read: func(context.Context, int64) (storage.StatusRecord, error) {
			return storage.StatusRecord{MeetingID: 42, Summary: tc.summary}, nil
		}}
		service := recordingService(t, meetings.RecordingConfig{Metadata: metadata, Files: memoryFiles{key: []byte("выжимка")}})
		got, err := service.Retry(context.Background(), 42, worker.OperationSummarize)
		if got != tc.want || !errors.Is(err, tc.wantErr) {
			t.Errorf("retry with state %q: got %+v, %v; want %+v, %v", tc.summary.State, got, err, tc.want, tc.wantErr)
		}
	}
}

func TestRetry(t *testing.T) {
	original, transcript := storage.FileKey{1}, storage.FileKey{2}
	failed := storage.OperationRecord{TaskID: 73, Attempt: 2, State: "failed"}
	ready := storage.OperationRecord{TaskID: 72, Attempt: 3, State: "transcribed", ResultKey: transcript}
	files := memoryFiles{original: []byte("audio"), transcript: []byte("текст")}
	withSpeech := meetings.RecordingConfig{Speech: speech.TestClient{}}
	withSummary := meetings.RecordingConfig{LLM: llm.TestClient{}}
	for _, tc := range []struct {
		name       string
		op         worker.Operation
		transcribe storage.OperationRecord
		summary    storage.OperationRecord
		files      memoryFiles
		config     meetings.RecordingConfig
		wantErr    error
	}{
		{"speech", "transcribe", failed, storage.OperationRecord{}, files, withSpeech, nil},
		{"LLM", "summarize", ready, failed, memoryFiles{transcript: []byte("текст")}, withSummary, nil},
		{"never started", "transcribe", storage.OperationRecord{}, storage.OperationRecord{}, files, withSpeech, meetings.ErrTaskNotStarted},
		{"speech disabled", "transcribe", failed, storage.OperationRecord{}, files, withSummary, meetings.ErrProviderDisabled},
		{"LLM disabled", "summarize", ready, failed, files, withSpeech, meetings.ErrProviderDisabled},
		{"original missing", "transcribe", failed, storage.OperationRecord{}, nil, withSpeech, storage.ErrFileNotFound},
		{"text missing", "summarize", ready, failed, memoryFiles{original: {}}, withSummary, storage.ErrFileNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := tc.config
			cfg.Files = tc.files
			cfg.Metadata = statusMetadata{read: func(_ context.Context, id int64) (storage.StatusRecord, error) {
				return storage.StatusRecord{MeetingID: id, OriginalKey: original, Transcription: tc.transcribe, Summary: tc.summary}, nil
			}}
			var retried worker.Task
			cfg.Queue = retryQueue{retry: func(task worker.Task) error {
				retried = task
				return nil
			}}
			got, err := recordingService(t, cfg).Retry(context.Background(), 42, tc.op)
			var want worker.Task
			if tc.wantErr == nil {
				want = worker.Task{ID: failed.TaskID, MeetingID: 42, Operation: tc.op, Attempt: failed.Attempt}
			}
			if !errors.Is(err, tc.wantErr) || got != (meetings.StartResult{TaskID: want.ID}) || retried != want {
				t.Fatalf("got %+v, %v, retried %+v; want %v, task %+v", got, err, retried, tc.wantErr, want)
			}
		})
	}
}

func TestRetryRechecksChangedAttemptOnce(t *testing.T) {
	original, transcript := storage.FileKey{1}, storage.FileKey{2}
	for _, tc := range []struct {
		state    string
		queueErr error
		want     meetings.StartResult
		wantErr  error
	}{
		{"created", worker.ErrTaskNotActive, meetings.StartResult{TaskID: 73}, nil},
		{"processing", worker.ErrTaskNotActive, meetings.StartResult{TaskID: 73}, nil},
		{"transcribed", worker.ErrTaskCompleted, meetings.StartResult{Text: "готово"}, nil},
		{"transcribed", worker.ErrTaskNotActive, meetings.StartResult{Text: "готово"}, nil},
		{"failed", worker.ErrTaskNotActive, meetings.StartResult{}, worker.ErrTaskFailed},
	} {
		t.Run(tc.state+"/"+tc.queueErr.Error(), func(t *testing.T) {
			record := storage.StatusRecord{MeetingID: 42, OriginalKey: original,
				Transcription: storage.OperationRecord{TaskID: 73, Attempt: 1, State: "failed"}}
			reads := 0
			metadata := statusMetadata{read: func(context.Context, int64) (storage.StatusRecord, error) {
				reads++
				return record, nil
			}}
			calls := 0
			queue := retryQueue{retry: func(worker.Task) error {
				calls++
				record.Transcription.State = tc.state
				if tc.state != "created" {
					record.Transcription.Attempt++
				}
				if tc.state == "transcribed" {
					record.Transcription.ResultKey = transcript
				}
				return tc.queueErr
			}}
			service := recordingService(t, meetings.RecordingConfig{
				Files:    memoryFiles{original: []byte("audio"), transcript: []byte("готово")},
				Metadata: metadata, Queue: queue, Speech: speech.TestClient{},
			})
			got, err := service.Retry(context.Background(), 42, worker.OperationTranscribe)
			if got != tc.want || !errors.Is(err, tc.wantErr) || calls != 1 || reads != 2 {
				t.Fatalf("got %+v, %v, %d retries, %d reads; want %+v, %v, one retry and two reads", got, err, calls, reads, tc.want, tc.wantErr)
			}
		})
	}
}
