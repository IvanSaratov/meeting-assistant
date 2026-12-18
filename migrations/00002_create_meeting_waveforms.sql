-- +goose Up
CREATE TABLE meeting_waveforms (
    meeting_id bigint PRIMARY KEY REFERENCES meetings ON DELETE CASCADE,
    state text NOT NULL,
    attempt bigint NOT NULL DEFAULT 0 CHECK (attempt >= 0),
    duration_ms bigint CHECK (duration_ms > 0),
    peaks bytea CHECK (octet_length(peaks) BETWEEN 1 AND 2048),
    CHECK (
        (state = 'ready' AND duration_ms IS NOT NULL AND peaks IS NOT NULL)
        OR (state IN ('pending', 'unavailable') AND duration_ms IS NULL AND peaks IS NULL)
    )
);
CREATE INDEX meeting_waveforms_pending_idx ON meeting_waveforms (meeting_id) WHERE state = 'pending';

-- +goose Down
DROP TABLE meeting_waveforms;
