package gigaam

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech/internal/cli"
)

// Session оставляет в памяти одну модель между последовательными записями.
type Session struct {
	client  Client
	tempDir string
	mu      sync.Mutex
	worker  *process
	idle    *time.Timer
}

// NewSession возвращает nil для старых и сторонних скриптов, которые
// принимают только одну запись. Не запускаем модель для проверки версии.
func (c Client) NewSession(tempDir string) *Session {
	if c.Validate() != nil {
		return nil
	}
	path, err := exec.LookPath(c.Binary)
	if err != nil {
		return nil
	}
	script, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer script.Close()
	const header = "#!/bin/sh\n# meeting-assistant: gigaam-worker-v1\n"
	var buf [len(header)]byte
	if _, err := io.ReadFull(script, buf[:]); err != nil || string(buf[:]) != header {
		return nil
	}
	return &Session{client: c, tempDir: tempDir}
}

// Close вызывается после остановки обработчиков.
func (s *Session) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.idle != nil {
		s.idle.Stop()
		s.idle = nil
	}
	if s.worker != nil {
		s.worker.stop()
		s.worker = nil
	}
}

func (s *Session) Transcribe(ctx context.Context, recording io.Reader) (string, error) {
	// Параллельная задача не ждёт занятую модель и не оставляет вторую в памяти.
	if !s.mu.TryLock() {
		return s.client.Transcribe(ctx, recording)
	}
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if recording == nil {
		return "", speech.ErrInvalidAudio
	}

	// В постоянном процессе stdin занят командами. FFmpeg читает отдельный файл.
	file, err := os.CreateTemp(s.tempDir, "meeting-gigaam-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	_, err = io.Copy(file, recording)
	if err := errors.Join(err, file.Close()); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return s.recognize(ctx, file.Name())
}

func (s *Session) recognize(ctx context.Context, path string) (string, error) {
	if s.idle != nil {
		s.idle.Stop()
		s.idle = nil
	}
	for {
		reused := s.worker != nil
		if !reused {
			p, err := s.client.start()
			if err != nil {
				return "", speech.ErrUnavailable
			}
			s.worker = p
		}
		stop := context.AfterFunc(ctx, s.worker.cancel)
		var text *string
		sendErr := s.worker.input.Encode(path)
		var readErr error
		if sendErr == nil {
			readErr = json.NewDecoder(s.worker.output).Decode(&text)
		}
		stop()
		if sendErr == nil && readErr == nil && ctx.Err() == nil {
			s.releaseAfterIdle()
			if text == nil {
				return "", speech.ErrInvalidAudio
			}
			transcript := strings.TrimSpace(*text)
			if transcript == "" {
				return "", speech.ErrNoSpeech
			}
			return transcript, nil
		}

		s.worker.stop()
		s.worker = nil
		if err := ctx.Err(); err != nil {
			return "", err
		}
		// Перезапускаем только процесс, который завершился во время простоя.
		// После успешной отправки повтор мог бы запустить распознавание дважды.
		if !reused || sendErr == nil {
			return "", speech.ErrUnavailable
		}
	}
}

// Модель может занимать несколько гигабайт. Освобождаем её после простоя.
func (s *Session) releaseAfterIdle() {
	var idle *time.Timer
	idle = time.AfterFunc(5*time.Minute, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.idle == idle {
			s.worker.stop()
			s.worker, s.idle = nil, nil
		}
	})
	s.idle = idle
}

type process struct {
	cmd    *exec.Cmd
	cancel context.CancelFunc
	input  *json.Encoder
	output io.Reader
}

func (c Client) start() (*process, error) {
	ctx, cancel := context.WithCancel(context.Background())
	cmd := cli.Command(ctx, c.Binary, c.args("--worker")...)
	input, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		cancel()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	return &process{cmd, cancel, json.NewEncoder(input), output}, nil
}

func (p *process) stop() {
	p.cancel()
	p.cmd.Wait()
}
