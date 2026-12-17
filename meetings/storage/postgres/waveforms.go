package postgres

import (
	"context"
	"database/sql"
	"errors"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/waveform"
)

var _ waveform.Store = (*MetadataStore)(nil)

// NextWaveform рассчитан на один обработчик. До публикации волна остаётся
// в очереди, чтобы после перезапуска можно было повторить прерванную попытку.
func (s *MetadataStore) NextWaveform(ctx context.Context) (waveform.Job, bool, error) {
	if s == nil || s.db == nil {
		return waveform.Job{}, false, errNoDatabase
	}
	const query = `UPDATE meeting_waveforms SET attempt = attempt + 1
		WHERE meeting_id = (
			SELECT meeting_id FROM meeting_waveforms WHERE state = 'pending'
			ORDER BY meeting_id LIMIT 1 FOR UPDATE SKIP LOCKED
		)
		RETURNING meeting_id, attempt`
	var job waveform.Job
	err := s.db.QueryRowContext(ctx, query).Scan(&job.MeetingID, &job.Attempt)
	if errors.Is(err, sql.ErrNoRows) {
		return waveform.Job{}, false, nil
	}
	if err != nil {
		return waveform.Job{}, false, databaseError("next_waveform", err)
	}
	return job, true, nil
}

// SaveWaveform публикует длительность и амплитуды одним обновлением.
func (s *MetadataStore) SaveWaveform(ctx context.Context, job waveform.Job, data waveform.Data) error {
	return s.finishWaveform(ctx, job, "ready", &data.DurationMS, data.Peaks)
}

// FailWaveform завершает обработку без волны, не меняя статус встречи.
func (s *MetadataStore) FailWaveform(ctx context.Context, job waveform.Job) error {
	return s.finishWaveform(ctx, job, "unavailable", nil, nil)
}

func (s *MetadataStore) finishWaveform(ctx context.Context, job waveform.Job, state string, durationMS *int64, peaks []byte) error {
	if s == nil || s.db == nil {
		return errNoDatabase
	}
	// Запоздавший результат можно отбросить без повторной обработки.
	const query = `UPDATE meeting_waveforms
		SET state = $3, duration_ms = $4, peaks = $5
		WHERE meeting_id = $1 AND attempt = $2 AND attempt > 0 AND state = 'pending'`
	_, err := s.db.ExecContext(ctx, query, job.MeetingID, job.Attempt, state, durationMS, peaks)
	return databaseError("finish_waveform", err, "meeting_id", job.MeetingID, "attempt", job.Attempt)
}

// Waveform возвращает unavailable и для старых встреч, у которых нет задания.
func (s *MetadataStore) Waveform(ctx context.Context, meetingID int64) (string, waveform.Data, error) {
	var data waveform.Data
	if s == nil || s.db == nil {
		return "", data, errNoDatabase
	}
	const query = `SELECT COALESCE(w.state, 'unavailable'), COALESCE(w.duration_ms, 0), w.peaks
		FROM meetings AS m
		LEFT JOIN meeting_waveforms AS w ON w.meeting_id = m.id
		WHERE m.id = $1`
	var state string
	err := s.db.QueryRowContext(ctx, query, meetingID).Scan(&state, &data.DurationMS, &data.Peaks)
	if errors.Is(err, sql.ErrNoRows) {
		return "", data, storage.ErrMeetingNotFound
	}
	return state, data, databaseError("waveform", err, "meeting_id", meetingID)
}
