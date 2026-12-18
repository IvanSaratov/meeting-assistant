package waveform

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

// Job отличает текущую попытку построения волны от прерванной.
type Job struct {
	MeetingID int64
	Attempt   int64
}

// Store выдаёт задания одному обработчику и принимает результат текущей попытки.
type Store interface {
	NextWaveform(context.Context) (Job, bool, error)
	SaveWaveform(context.Context, Job, Data) error
	FailWaveform(context.Context, Job) error
}

// Worker последовательно строит волны, не занимая место в пуле распознавания.
type Worker struct {
	Store         Store
	OpenRecording func(context.Context, int64) (io.ReadCloser, error)
	TempDir       string
	PollInterval  time.Duration
}

// Run запускается один раз на весь сервер. До публикации волна остаётся
// в очереди, поэтому после остановки отдельная сверка не нужна.
func (w Worker) Run(ctx context.Context) {
	if w.PollInterval <= 0 {
		w.PollInterval = time.Second
	}
	var backoff time.Duration
	for ctx.Err() == nil {
		job, ok, err := w.Store.NextWaveform(ctx)
		if err == nil && ok {
			err = w.process(ctx, job)
		}
		delay := w.PollInterval
		if err != nil {
			// После потери ответа на запись сначала заново читаем очередь.
			backoff = min(5*time.Second, max(250*time.Millisecond, 2*backoff))
			delay = backoff
		} else {
			backoff = 0
			if ok {
				continue
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

var errReadRecording = errors.New("cannot read recording for waveform")

func (w Worker) process(ctx context.Context, job Job) error {
	task, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	data, err := w.build(task, job.MeetingID)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, storage.ErrDatabaseUnavailable) {
		return err
	}
	if task.Err() != nil {
		err = task.Err()
	}
	if err == nil {
		return w.Store.SaveWaveform(ctx, job, data)
	}
	// Один повтор при сбое чтения. Повреждённый звук повторно не декодируем.
	if job.Attempt == 1 && errors.Is(err, errReadRecording) && !errors.Is(err, storage.ErrFileNotFound) {
		return err
	}
	slog.Warn("waveform unavailable", "meeting_id", job.MeetingID, "attempt", job.Attempt)
	return w.Store.FailWaveform(ctx, job)
}

func (w Worker) build(ctx context.Context, id int64) (Data, error) {
	src, err := w.OpenRecording(ctx, id)
	if err != nil {
		return Data{}, errors.Join(errReadRecording, err)
	}
	if file, ok := src.(io.ReadSeeker); ok {
		defer src.Close()
		return Decode(ctx, file)
	}

	// Для M4A нужна перемотка. Копия также освобождает соединение
	// PostgreSQL до начала декодирования длинной записи.
	file, err := os.CreateTemp(w.TempDir, "meeting-waveform-*")
	if err != nil {
		src.Close()
		return Data{}, err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	_, err = io.Copy(file, src)
	if err := errors.Join(err, src.Close()); err != nil {
		return Data{}, errors.Join(errReadRecording, err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return Data{}, err
	}
	return Decode(ctx, file)
}
