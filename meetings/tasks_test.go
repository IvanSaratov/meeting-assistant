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

func TestTaskLogsIdentifyProviderWithoutContent(t *testing.T) {
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	for _, op := range []worker.Operation{worker.OperationTranscribe, worker.OperationSummarize} {
		task := worker.Task{ID: 73, MeetingID: 42, Attempt: 2, Operation: op}
		metadata := &taskMetadata{current: task}
		service := recordingService(t, meetings.RecordingConfig{
			Metadata: metadata, Queue: startQueue{},
			Files: memoryFiles{{1}: []byte("private audio"), {2}: []byte("private transcript")},
			Speech: speechFunc(func(context.Context, io.Reader) (string, error) {
				return "private result", fmt.Errorf("private token: %w", speech.ErrInvalidAudio)
			}),
			LLM: llmFunc(func(context.Context, string) (string, error) {
				return "", meetings.TaskError("private provider response")
			}),
		})
		output.Reset()
		if err := service.HandleTask(context.Background(), task); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(output.String(), "private") {
			t.Fatal("sensitive data in log")
		}
		want := "speech"
		if op == worker.OperationSummarize {
			want = "llm"
		}
		decoder := json.NewDecoder(&output)
		var called, failed bool
		for decoder.More() {
			var event map[string]any
			if err := decoder.Decode(&event); err != nil {
				t.Fatal(err)
			}
			if event["meeting_id"] != 42.0 || event["task_id"] != 73.0 || event["operation"] != string(op) || event["attempt"] != 2.0 {
				t.Fatalf("missing task details: %v", event)
			}
			if event["msg"] == "provider called" && event["provider"] == want {
				called = true
			}
			if event["level"] == "ERROR" && event["reason"] != nil {
				failed = true
			}
		}
		if !called || !failed {
			t.Fatalf("%s: called=%v failed=%v", op, called, failed)
		}
	}
}

func TestTaskHandlerReopensInput(t *testing.T) {
	ctx := context.Background()
	const audio, transcript = "audio\x00\xff", "текст встречи"
	for _, tc := range []struct {
		op   worker.Operation
		want string
	}{
		{worker.OperationTranscribe, audio},
		{worker.OperationSummarize, transcript},
	} {
		t.Run(string(tc.op), func(t *testing.T) {
			metadata := &taskMetadata{}
			files := memoryFiles{{1}: []byte(audio), {2}: []byte(transcript)}
			calls := 0
			process := func(_ context.Context, input io.Reader) (string, error) {
				calls++
				if calls == 1 {
					_, _ = io.CopyN(io.Discard, input, 2)
					return "", meetings.TaskError("Сбой провайдера")
				}
				got, err := io.ReadAll(input)
				if err != nil || string(got) != tc.want {
					t.Fatalf("got %q, %v; want %q", got, err, tc.want)
				}
				return "результат", nil
			}
			cfg := meetings.RecordingConfig{Files: files, Metadata: metadata, Queue: startQueue{}}
			if tc.op == worker.OperationTranscribe {
				cfg.Speech = speechFunc(process)
			} else {
				cfg.LLM = llmFunc(func(ctx context.Context, text string) (string, error) {
					return process(ctx, strings.NewReader(text))
				})
			}
			handle := recordingService(t, cfg).HandleTask
			task := worker.Task{ID: 73, MeetingID: 42, Operation: tc.op, Attempt: 1}
			metadata.current = task
			if err := handle(ctx, task); err != nil || metadata.failed != task {
				t.Fatalf("first attempt: %+v, %v", metadata, err)
			}
			task.Attempt++
			metadata.current = task
			if err := handle(ctx, metadata.failed); err != nil || calls != 1 {
				t.Fatalf("stale attempt: %v, %d calls", err, calls)
			}
			if err := handle(ctx, task); err != nil || metadata.completed != task || calls != 2 {
				t.Fatalf("second attempt: %+v, %v, %d calls", metadata, err, calls)
			}
		})
	}
}

func (m *taskMetadata) FailTask(_ context.Context, task worker.Task, reason string) error {
	m.failed, m.reason = task, reason
	return m.err
}

func (m *taskMetadata) CompleteTask(_ context.Context, task worker.Task, key storage.FileKey) error {
	m.completed, m.result = task, key
	return m.err
}

func TestHandleTranscription(t *testing.T) {
	recording, err := os.ReadFile("speech/testdata/meeting.txt")
	if err != nil {
		t.Fatal(err)
	}
	task := worker.Task{ID: 73, MeetingID: 42, Operation: worker.OperationTranscribe, Attempt: 1}
	for _, tc := range []struct {
		name       string
		client     speech.Client
		input      []byte
		wantReason string
	}{
		{"control file", speech.TestClient{}, recording, ""},
		{"unknown recording", speech.TestClient{}, []byte("unknown"), "Не удалось выполнить расшифровку"},
		{"disabled after enqueue", nil, recording, "Провайдер обработки отключён"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metadata := &taskMetadata{current: task}
			files := memoryFiles{{1}: tc.input}
			service := recordingService(t, meetings.RecordingConfig{
				Metadata: metadata, Files: files, Queue: startQueue{}, Speech: tc.client,
			})
			if err := service.HandleTask(context.Background(), task); err != nil {
				t.Fatal(err)
			}
			if tc.wantReason != "" {
				if metadata.failed != task || metadata.reason != tc.wantReason || metadata.completed.ID != 0 || len(files) != 1 {
					t.Fatalf("got %+v and %d files, want failed task without result", metadata, len(files))
				}
				return
			}
			if metadata.completed != task || metadata.failed.ID != 0 || len(files) != 2 || len(files[metadata.result]) == 0 {
				t.Fatalf("got %+v and %d files, want published transcript", metadata, len(files))
			}
		})
	}
}

func TestHandleSummary(t *testing.T) {
	task := worker.Task{ID: 74, MeetingID: 42, Operation: worker.OperationSummarize, Attempt: 1}
	metadata := &taskMetadata{current: task}
	files := memoryFiles{{1}: []byte("audio"), {2}: []byte(testmeeting.Transcript)}
	service := recordingService(t, meetings.RecordingConfig{
		Metadata: metadata, Files: files, Queue: startQueue{}, LLM: llm.TestClient{},
		Speech: speechFunc(func(context.Context, io.Reader) (string, error) {
			t.Fatal("summary triggered speech recognition")
			return "", nil
		}),
	})
	if err := service.HandleTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if metadata.completed != task || len(files) != 3 || string(files[metadata.result]) != testmeeting.Summary {
		t.Fatalf("want a separate summary, got %+v and %d files", metadata, len(files))
	}
	if string(files[storage.FileKey{2}]) != testmeeting.Transcript {
		t.Fatal("transcript changed")
	}
}

func TestHandleSummaryFailure(t *testing.T) {
	task := worker.Task{ID: 74, MeetingID: 42, Operation: worker.OperationSummarize, Attempt: 1}
	failed := func(err error) llm.Client {
		return llmFunc(func(context.Context, string) (string, error) {
			return "начало", fmt.Errorf("request token=secret: %w", err)
		})
	}
	for _, tc := range []struct {
		name   string
		client llm.Client
		reason string
	}{
		{"disabled after enqueue", nil, "Провайдер обработки отключён"},
		{"empty response", llmFunc(func(context.Context, string) (string, error) {
			return " \n", nil
		}), "Не удалось составить выжимку"},
		{"partial response", failed(errors.New("internal")), "Не удалось составить выжимку"},
		{"access denied", failed(llm.ErrAccessDenied), "Нет доступа к языковой модели"},
		{"quota", failed(llm.ErrQuotaExceeded), "Исчерпан лимит токенов языковой модели"},
		{"rate limit", failed(llm.ErrRateLimited), "Слишком много запросов к языковой модели"},
		{"request rejected", failed(llm.ErrInvalidRequest), "Языковая модель отклонила запрос. Проверьте длину текста и настройки модели"},
		{"unavailable", failed(llm.ErrUnavailable), "Языковая модель недоступна"},
		{"invalid response", failed(llm.ErrInvalidResponse), "Языковая модель вернула некорректный ответ"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metadata := &taskMetadata{current: task}
			files := memoryFiles{{2}: []byte("текст встречи")}
			service := recordingService(t, meetings.RecordingConfig{
				Metadata: metadata, Files: files, Queue: startQueue{}, LLM: tc.client,
			})
			if err := service.HandleTask(context.Background(), task); err != nil {
				t.Fatal(err)
			}
			if metadata.failed != task || metadata.reason != tc.reason || metadata.completed.ID != 0 || len(files) != 1 {
				t.Fatalf("got %+v and %d files, want %q without publication", metadata, len(files), tc.reason)
			}
		})
	}
}

func TestSummaryRequiresCompleteTranscript(t *testing.T) {
	task := worker.Task{ID: 74, MeetingID: 42, Operation: worker.OperationSummarize, Attempt: 1}
	for _, files := range []storage.FileStore{interruptedResult{}, memoryFiles{{2}: []byte(" \n")}} {
		metadata := &taskMetadata{current: task}
		service := recordingService(t, meetings.RecordingConfig{
			Metadata: metadata, Files: files, Queue: startQueue{},
			LLM: llmFunc(func(context.Context, string) (string, error) {
				t.Fatal("LLM called without a complete transcript")
				return "", nil
			}),
		})
		if err := service.HandleTask(context.Background(), task); err != nil {
			t.Fatal(err)
		}
		if metadata.failed != task || metadata.reason != "Не удалось прочитать расшифровку" || metadata.completed.ID != 0 {
			t.Fatalf("got %+v, want failed task without a summary", metadata)
		}
	}
}

func TestSummaryReleasesTranscriptBeforeCallingLLM(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	task := worker.Task{ID: 74, MeetingID: 42, Operation: worker.OperationSummarize, Attempt: 1}
	metadata := &taskMetadata{current: task}
	text := strings.Repeat("Первая строка.\n", 12000) + "Последняя строка.\n"
	files := &listFile{Reader: strings.NewReader(text)}
	service := recordingService(t, meetings.RecordingConfig{
		Metadata: metadata, Files: files, Queue: startQueue{},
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
	if err := service.HandleTask(ctx, task); !errors.Is(err, context.Canceled) || metadata.completed.ID != 0 || metadata.failed.ID != 0 {
		t.Fatalf("after cancellation: %v, %+v", err, metadata)
	}
}

func TestTaskHandlerRecordsFailure(t *testing.T) {
	const reason = "Исчерпан лимит распознавания речи"
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"provider", fmt.Errorf("request token=secret: %w", meetings.TaskError(reason)), reason},
		{"timeout", fmt.Errorf("request: %w", context.DeadlineExceeded), "Истекло время ожидания ответа"},
		{"invalid audio", speech.ErrInvalidAudio, "Формат аудио не поддерживается или файл повреждён"},
		{"unavailable", fmt.Errorf("model path: %w", speech.ErrUnavailable), "Распознавание речи недоступно"},
		{"no speech", speech.ErrNoSpeech, "В записи не удалось распознать речь"},
		{"internal", errors.New("request token=secret"), "Не удалось выполнить расшифровку"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metadata := &taskMetadata{}
			files := memoryFiles{{1}: []byte("audio")}
			task := worker.Task{ID: 73, MeetingID: 42, Operation: worker.OperationTranscribe, Attempt: 2}
			metadata.current = task
			client := speechFunc(func(context.Context, io.Reader) (string, error) {
				return "неполный ответ", tc.err
			})
			service := recordingService(t, meetings.RecordingConfig{
				Files: files, Metadata: metadata, Queue: startQueue{}, Speech: client,
			})
			if err := service.HandleTask(context.Background(), task); err != nil {
				t.Fatal(err)
			}
			if metadata.failed != task || metadata.reason != tc.want || metadata.completed.ID != 0 || len(files) != 1 {
				t.Fatalf("got %+v and %d files, want failed task %+v with reason %q", metadata, len(files), task, tc.want)
			}
		})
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
			metadata := &taskMetadata{err: tc.storeErr}
			task := worker.Task{ID: 73, MeetingID: 42, Operation: worker.OperationSummarize, Attempt: 2}
			metadata.current = task
			service := recordingService(t, meetings.RecordingConfig{
				Files: memoryFiles{{2}: []byte("текст")}, Metadata: metadata, Queue: startQueue{},
				LLM: llmFunc(func(context.Context, string) (string, error) {
					return "выжимка", tc.processErr
				}),
			})
			if err := service.HandleTask(context.Background(), task); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if tc.processErr == nil {
				if metadata.completed != task || metadata.failed.ID != 0 {
					t.Fatalf("unexpected publication: %+v", metadata)
				}
			} else if metadata.failed != task || metadata.reason != "Не удалось составить выжимку" || metadata.completed.ID != 0 {
				t.Fatalf("unexpected failure: %+v", metadata)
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
	if _, err := meetings.NewRecordingService(meetings.RecordingConfig{
		Files: memoryFiles{}, Metadata: &taskMetadata{}, SpeechTimeout: -time.Second,
	}); err == nil {
		t.Fatal("negative speech timeout accepted")
	}
	if _, err := meetings.NewRecordingService(meetings.RecordingConfig{
		Files: memoryFiles{}, Metadata: &taskMetadata{}, LLMTimeout: -time.Second,
	}); err == nil {
		t.Fatal("negative LLM timeout accepted")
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
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			task := worker.Task{ID: 73, MeetingID: 42, Operation: tc.op, Attempt: 1}
			metadata := &taskMetadata{current: task}
			cfg := meetings.RecordingConfig{Files: tc.files, Metadata: metadata, Queue: startQueue{}}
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
			service := recordingService(t, cfg)
			if err := service.HandleTask(ctx, task); err != nil {
				t.Fatal(err)
			}
			if metadata.failed != task || metadata.reason != "Истекло время ожидания ответа" || metadata.completed.ID != 0 {
				t.Fatalf("want timeout without result, got %+v", metadata)
			}
		})
	}
}

func TestTaskHandlerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	task := worker.Task{ID: 73, MeetingID: 42, Operation: worker.OperationTranscribe, Attempt: 1}
	metadata := &taskMetadata{current: task}
	calls := 0
	client := speechFunc(func(ctx context.Context, input io.Reader) (string, error) {
		calls++
		cancel()
		if _, err := input.Read(make([]byte, 1)); !errors.Is(err, context.Canceled) {
			t.Fatalf("read after cancellation: got %v", err)
		}
		return "", ctx.Err()
	})
	service := recordingService(t, meetings.RecordingConfig{
		Files: memoryFiles{{1}: []byte("audio")}, Metadata: metadata, Queue: startQueue{}, Speech: client,
	})
	for range 2 {
		if err := service.HandleTask(ctx, task); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want cancellation", err)
		}
	}
	if calls != 1 || metadata.failed.ID != 0 || metadata.completed.ID != 0 {
		t.Fatalf("after cancellation: %d calls, metadata %+v", calls, metadata)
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

func TestTaskHandlerCanceledWhileOpeningInput(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	task := worker.Task{ID: 73, MeetingID: 42, Operation: worker.OperationTranscribe, Attempt: 2}
	files := cancelOnOpen{memoryFiles{{1}: []byte("audio")}, cancel}
	metadata := &taskMetadata{current: task}
	client := speechFunc(func(context.Context, io.Reader) (string, error) {
		t.Fatal("provider called after cancellation")
		return "", nil
	})
	service := recordingService(t, meetings.RecordingConfig{
		Files: files, Metadata: metadata, Queue: startQueue{}, Speech: client,
	})
	if err := service.HandleTask(ctx, task); !errors.Is(err, context.Canceled) || metadata.failed.ID != 0 || metadata.completed.ID != 0 {
		t.Fatalf("after cancellation during Open: %v, %+v", err, metadata)
	}
}
