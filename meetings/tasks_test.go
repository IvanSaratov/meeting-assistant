package meetings_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/internal/testmeeting"
	"github.com/IvanSaratov/meeting-assistant/meetings/llm"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

type speechFunc func(context.Context, io.Reader) (string, error)

func (f speechFunc) Transcribe(ctx context.Context, input io.Reader) (string, error) {
	return f(ctx, input)
}

type llmFunc func(context.Context, string) (string, error)

func (f llmFunc) Summarize(ctx context.Context, text string) (string, error) {
	return f(ctx, text)
}

func summaryResponse(text string, err error) llmFunc {
	return func(context.Context, string) (string, error) { return text, err }
}

type taskMetadata struct {
	storage.MetadataStore
	current           worker.Task
	failed, completed worker.Task
	result            storage.FileKey
	reason            string
	err               error
}

func (m *taskMetadata) Status(context.Context, int64) (storage.StatusRecord, error) {
	active := storage.OperationRecord{TaskID: m.current.ID, Attempt: m.current.Attempt, State: "processing"}
	record := storage.StatusRecord{MeetingID: m.current.MeetingID, OriginalKey: storage.FileKey{1}, Transcription: active}
	if m.current.Operation == worker.OperationSummarize {
		record.Transcription = storage.OperationRecord{State: "transcribed", ResultKey: storage.FileKey{2}}
		record.Summary = active
	}
	return record, nil
}

func (m *taskMetadata) FailTask(_ context.Context, task worker.Task, reason string) error {
	m.failed, m.reason = task, reason
	return m.err
}

func (m *taskMetadata) CompleteTask(_ context.Context, task worker.Task, result storage.TaskResult) error {
	m.completed, m.result = task, result.Key
	return m.err
}

func taskService(t *testing.T, op worker.Operation, cfg meetings.RecordingConfig) (*meetings.RecordingService, *taskMetadata) {
	t.Helper()
	task := worker.Task{ID: 73, MeetingID: 42, Operation: op, Attempt: 2}
	metadata := &taskMetadata{current: task}
	cfg.Metadata, cfg.Queue = metadata, startQueue{}
	return recordingService(t, cfg), metadata
}

func (m *taskMetadata) checkFailure(t *testing.T, want string) {
	t.Helper()
	if m.failed != m.current || m.completed.ID != 0 || m.reason != want {
		t.Fatalf("got %+v, want failed task with reason %q", m, want)
	}
}

func TestTaskLogsIdentifyProviderWithoutContent(t *testing.T) {
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	for _, tc := range []struct {
		op               worker.Operation
		provider, reason string
	}{
		{worker.OperationTranscribe, "speech", "Формат аудио не поддерживается или файл повреждён"},
		{worker.OperationSummarize, "llm", "private provider response"},
	} {
		output.Reset()
		files := memoryFiles{{1}: []byte("private audio"), {2}: []byte("private transcript")}
		service, metadata := taskService(t, tc.op, meetings.RecordingConfig{
			Files: files,
			Speech: speechFunc(func(context.Context, io.Reader) (string, error) {
				return "private result", fmt.Errorf("private token: %w", speech.ErrInvalidAudio)
			}),
			LLM: summaryResponse("", fmt.Errorf("private token: %w", meetings.TaskError(tc.reason))),
		})
		if err := service.HandleTask(t.Context(), metadata.current); err != nil {
			t.Fatal(err)
		}
		metadata.checkFailure(t, tc.reason)
		if len(files) != 2 {
			t.Fatal("saved partial result")
		}
		if strings.Contains(output.String(), "private") {
			t.Fatal("sensitive data in log")
		}
		decoder := json.NewDecoder(&output)
		var called, failed bool
		for decoder.More() {
			var event map[string]any
			if err := decoder.Decode(&event); err != nil {
				t.Fatal(err)
			}
			if event["meeting_id"] != 42.0 || event["task_id"] != 73.0 || event["operation"] != string(tc.op) || event["attempt"] != 2.0 {
				t.Fatalf("missing task details: %v", event)
			}
			if event["msg"] == "provider called" && event["provider"] == tc.provider {
				called = true
			}
			if event["level"] == "ERROR" && event["reason"] != nil {
				failed = true
			}
		}
		if !called || !failed {
			t.Fatalf("%s: called=%v failed=%v", tc.op, called, failed)
		}
	}
}

func TestTaskHandlerReopensInput(t *testing.T) {
	audio, err := os.ReadFile("speech/testdata/meeting.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		op   worker.Operation
		want string
	}{
		{worker.OperationTranscribe, testmeeting.Transcript},
		{worker.OperationSummarize, testmeeting.Summary},
	} {
		t.Run(string(tc.op), func(t *testing.T) {
			files := memoryFiles{{1}: audio, {2}: []byte(testmeeting.Transcript)}
			calls := 0
			const failure = meetings.TaskError("Сбой провайдера")
			service, metadata := taskService(t, tc.op, meetings.RecordingConfig{
				Files: files,
				Speech: speechFunc(func(ctx context.Context, input io.Reader) (string, error) {
					if tc.op != worker.OperationTranscribe {
						t.Fatal("summary triggered speech recognition")
					}
					calls++
					if calls == 1 {
						_, _ = io.CopyN(io.Discard, input, 2)
						return "", failure
					}
					return speech.TestClient{}.Transcribe(ctx, input)
				}),
				LLM: llmFunc(func(ctx context.Context, text string) (string, error) {
					calls++
					if calls == 1 {
						return "", failure
					}
					return llm.TestClient{}.Summarize(ctx, text)
				}),
			})
			first := metadata.current
			if err := service.HandleTask(t.Context(), first); err != nil {
				t.Fatal(err)
			}
			metadata.checkFailure(t, failure.Error())
			metadata.current.Attempt++
			if err := service.HandleTask(t.Context(), first); err != nil || calls != 1 {
				t.Fatalf("stale attempt: %v, %d calls", err, calls)
			}
			err := service.HandleTask(t.Context(), metadata.current)
			if err != nil || metadata.failed != first || metadata.completed != metadata.current || calls != 2 {
				t.Fatalf("retry: %+v, %v, %d calls", metadata, err, calls)
			}
			if len(files) != 3 || string(files[metadata.result]) != tc.want || string(files[storage.FileKey{2}]) != testmeeting.Transcript {
				t.Fatal("missing result or overwritten transcript")
			}
		})
	}
}

func TestTaskFailureDoesNotPublishResult(t *testing.T) {
	empty := summaryResponse(" \n", nil)
	partial := summaryResponse("начало", errors.New("request token=secret"))
	for _, tc := range []struct {
		name   string
		op     worker.Operation
		speech speech.Client
		llm    llm.Client
		want   string
	}{
		{"unknown recording", worker.OperationTranscribe, speech.TestClient{}, nil, "Не удалось выполнить расшифровку"},
		{"speech disabled", worker.OperationTranscribe, nil, nil, "Провайдер обработки отключён"},
		{"LLM disabled", worker.OperationSummarize, nil, nil, "Провайдер обработки отключён"},
		{"empty response", worker.OperationSummarize, nil, empty, "Не удалось составить выжимку"},
		{"partial response", worker.OperationSummarize, nil, partial, "Не удалось составить выжимку"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := memoryFiles{{1}: []byte("unknown"), {2}: []byte("текст встречи")}
			service, metadata := taskService(t, tc.op, meetings.RecordingConfig{Files: files, Speech: tc.speech, LLM: tc.llm})
			if err := service.HandleTask(t.Context(), metadata.current); err != nil {
				t.Fatal(err)
			}
			metadata.checkFailure(t, tc.want)
			if len(files) != 2 {
				t.Fatal("saved partial result")
			}
		})
	}
}

func TestSummaryRequiresCompleteTranscript(t *testing.T) {
	for _, files := range []storage.FileStore{interruptedResult{}, memoryFiles{{2}: []byte(" \n")}} {
		service, metadata := taskService(t, worker.OperationSummarize, meetings.RecordingConfig{
			Files: files,
			LLM: llmFunc(func(context.Context, string) (string, error) {
				t.Fatal("LLM called without a complete transcript")
				return "", nil
			}),
		})
		if err := service.HandleTask(t.Context(), metadata.current); err != nil {
			t.Fatal(err)
		}
		metadata.checkFailure(t, "Не удалось прочитать расшифровку")
	}
}

func TestSummaryReleasesTranscriptBeforeCallingLLM(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	text := strings.Repeat("Первая строка.\n", 12000) + "Последняя строка.\n"
	files := &listFile{Reader: strings.NewReader(text)}
	service, metadata := taskService(t, worker.OperationSummarize, meetings.RecordingConfig{
		Files: files,
		LLM: llmFunc(func(callCtx context.Context, got string) (string, error) {
			if !files.closed || got != text {
				t.Fatalf("closed=%t, got %d bytes; want closed input and %d bytes", files.closed, len(got), len(text))
			}
			cancel()
			if callCtx.Err() != context.Canceled {
				t.Fatal("worker cancellation did not reach LLM")
			}
			return "поздний ответ", nil
		}),
	})
	if err := service.HandleTask(ctx, metadata.current); !errors.Is(err, context.Canceled) || metadata.completed.ID != 0 || metadata.failed.ID != 0 {
		t.Fatalf("after cancellation: %v, %+v", err, metadata)
	}
}

type unavailableFiles struct {
	storage.FileStore
	onRead bool
}

func (f unavailableFiles) Open(context.Context, storage.FileKey) (io.ReadCloser, error) {
	err := fmt.Errorf("open file: %w", storage.ErrDatabaseUnavailable)
	if f.onRead {
		return io.NopCloser(iotest.ErrReader(err)), nil
	}
	return nil, err
}

func TestTaskPreservesDatabaseError(t *testing.T) {
	for _, tc := range []struct {
		op     worker.Operation
		onRead bool
	}{
		{worker.OperationTranscribe, false},
		{worker.OperationTranscribe, true},
		{worker.OperationSummarize, true},
	} {
		service, metadata := taskService(t, tc.op, meetings.RecordingConfig{
			Files: unavailableFiles{onRead: tc.onRead}, Speech: speech.TestClient{}, LLM: llm.TestClient{},
		})
		err := service.HandleTask(t.Context(), metadata.current)
		if !errors.Is(err, storage.ErrDatabaseUnavailable) || metadata.failed.ID != 0 || metadata.completed.ID != 0 {
			t.Errorf("%s onRead=%t: %v, %+v", tc.op, tc.onRead, err, metadata)
		}
	}
}

func TestTaskHandlerPersistenceErrors(t *testing.T) {
	dbErr := errors.New("database unavailable")
	providerErr := errors.New("provider unavailable")
	stale := fmt.Errorf("task: %w", worker.ErrTaskNotActive)
	for _, tc := range []struct {
		name       string
		processErr error
		storeErr   error
		want       error
	}{
		{"failure not saved", providerErr, dbErr, dbErr},
		{"success not confirmed", nil, dbErr, dbErr},
		{"late failure", providerErr, stale, nil},
		{"late success", nil, stale, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, metadata := taskService(t, worker.OperationSummarize, meetings.RecordingConfig{
				Files: memoryFiles{{2}: []byte("текст")},
				LLM:   summaryResponse("выжимка", tc.processErr),
			})
			metadata.err = tc.storeErr
			if err := service.HandleTask(t.Context(), metadata.current); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if tc.processErr != nil {
				metadata.checkFailure(t, "Не удалось составить выжимку")
			} else if metadata.completed != metadata.current || metadata.failed.ID != 0 {
				t.Fatalf("unexpected publication: %+v", metadata)
			}
		})
	}
}

type slowFiles struct{ memoryFiles }

func (slowFiles) Open(ctx context.Context, _ storage.FileKey) (io.ReadCloser, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestTaskTimeout(t *testing.T) {
	for _, cfg := range []meetings.RecordingConfig{{SpeechTimeout: -1}, {LLMTimeout: -1}} {
		cfg.Files, cfg.Metadata = memoryFiles{}, &taskMetadata{}
		if _, err := meetings.NewRecordingService(cfg); err == nil {
			t.Fatalf("negative timeout accepted: %+v", cfg)
		}
	}
	for _, tc := range []struct {
		name  string
		op    worker.Operation
		files storage.FileStore
	}{
		{"opening recording", worker.OperationTranscribe, slowFiles{}},
		{"running recognition", worker.OperationTranscribe, memoryFiles{{1}: []byte("audio")}},
		{"opening transcript", worker.OperationSummarize, slowFiles{}},
		{"running summary", worker.OperationSummarize, memoryFiles{{2}: []byte("текст")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			cfg := meetings.RecordingConfig{Files: tc.files}
			if tc.op == worker.OperationTranscribe {
				cfg.SpeechTimeout = 20 * time.Millisecond
				cfg.Speech = speechFunc(func(ctx context.Context, _ io.Reader) (string, error) {
					<-ctx.Done()
					return "поздний ответ", nil
				})
			} else {
				cfg.LLMTimeout = 20 * time.Millisecond
				cfg.LLM = llmFunc(func(ctx context.Context, _ string) (string, error) {
					<-ctx.Done()
					return "поздний ответ", nil
				})
			}
			service, metadata := taskService(t, tc.op, cfg)
			if err := service.HandleTask(ctx, metadata.current); err != nil {
				t.Fatal(err)
			}
			metadata.checkFailure(t, "Истекло время ожидания ответа")
		})
	}
}

type cancelOnOpen struct {
	memoryFiles
	cancel context.CancelFunc
}

func (f cancelOnOpen) Open(ctx context.Context, key storage.FileKey) (io.ReadCloser, error) {
	input, err := f.memoryFiles.Open(ctx, key)
	f.cancel()
	return input, err
}

func TestTaskHandlerCancellation(t *testing.T) {
	for _, stage := range []string{"open", "read"} {
		t.Run(stage, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			files := memoryFiles{{1}: []byte("audio")}
			cfg := meetings.RecordingConfig{Files: files}
			wantCalls := 1
			if stage == "open" {
				cfg.Files = cancelOnOpen{files, cancel}
				wantCalls = 0
			}
			calls := 0
			cfg.Speech = speechFunc(func(ctx context.Context, input io.Reader) (string, error) {
				calls++
				cancel()
				if _, err := input.Read(make([]byte, 1)); !errors.Is(err, context.Canceled) {
					t.Fatalf("read after cancellation: got %v", err)
				}
				return "", ctx.Err()
			})
			service, metadata := taskService(t, worker.OperationTranscribe, cfg)
			for range 2 {
				if err := service.HandleTask(ctx, metadata.current); !errors.Is(err, context.Canceled) {
					t.Fatalf("got %v, want cancellation", err)
				}
			}
			if calls != wantCalls || metadata.failed.ID != 0 || metadata.completed.ID != 0 {
				t.Fatalf("after cancellation: %d calls, metadata %+v", calls, metadata)
			}
		})
	}
}
