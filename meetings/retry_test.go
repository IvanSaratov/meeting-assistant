package meetings_test

import (
	"context"
	"errors"
	"slices"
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
		service := recordingService(t, meetings.RecordingConfig{
			Metadata: storedMeeting(storage.StatusRecord{MeetingID: 42, Summary: tc.summary}),
			Files:    memoryFiles{key: []byte("выжимка")},
		})
		got, err := service.Retry(t.Context(), 42, worker.OperationSummarize)
		if got != tc.want || !errors.Is(err, tc.wantErr) {
			t.Errorf("retry with state %q: got %+v, %v; want %+v, %v", tc.summary.State, got, err, tc.want, tc.wantErr)
		}
	}
}

func TestRetry(t *testing.T) {
	original, transcript := storage.FileKey{1}, storage.FileKey{2}
	failed := storage.OperationRecord{TaskID: 73, Attempt: 2, State: "failed"}
	uploaded := storage.StatusRecord{MeetingID: 42, OriginalKey: original}
	speechFailed := uploaded
	speechFailed.Transcription = failed
	summaryFailed := uploaded
	summaryFailed.Transcription = storage.OperationRecord{TaskID: 72, Attempt: 3, State: "transcribed", ResultKey: transcript}
	summaryFailed.Summary = failed
	files := memoryFiles{original: []byte("audio"), transcript: []byte("текст")}
	withSpeech := meetings.RecordingConfig{Speech: speech.TestClient{}}
	withSummary := meetings.RecordingConfig{LLM: llm.TestClient{}}
	for _, tc := range []struct {
		name    string
		op      worker.Operation
		status  storage.StatusRecord
		files   memoryFiles
		config  meetings.RecordingConfig
		wantErr error
	}{
		{"speech", "transcribe", speechFailed, files, withSpeech, nil},
		{"LLM", "summarize", summaryFailed, memoryFiles{transcript: []byte("текст")}, withSummary, nil},
		{"never started", "transcribe", uploaded, files, withSpeech, meetings.ErrTaskNotStarted},
		{"speech disabled", "transcribe", speechFailed, files, withSummary, meetings.ErrProviderDisabled},
		{"LLM disabled", "summarize", summaryFailed, files, withSpeech, meetings.ErrProviderDisabled},
		{"original missing", "transcribe", speechFailed, nil, withSpeech, storage.ErrFileNotFound},
		{"text missing", "summarize", summaryFailed, memoryFiles{original: {}}, withSummary, storage.ErrFileNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := tc.config
			cfg.Files = tc.files
			cfg.Metadata = storedMeeting(tc.status)
			var retried []worker.Task
			cfg.Queue = retryQueue{retry: func(task worker.Task) error {
				retried = append(retried, task)
				return nil
			}}
			got, err := recordingService(t, cfg).Retry(t.Context(), 42, tc.op)
			var want meetings.StartResult
			var tasks []worker.Task
			if tc.wantErr == nil {
				want.TaskID = failed.TaskID
				tasks = []worker.Task{{ID: failed.TaskID, MeetingID: 42, Operation: tc.op, Attempt: failed.Attempt}}
			}
			if !errors.Is(err, tc.wantErr) || got != want || !slices.Equal(retried, tasks) {
				t.Fatalf("got %+v, %v, retried %+v, want %+v, %v, retries %+v", got, err, retried, want, tc.wantErr, tasks)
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
