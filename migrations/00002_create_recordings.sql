-- +goose Up
CREATE TABLE recording_originals (
    original_key bytea PRIMARY KEY CHECK (octet_length(original_key) = 32),
    sha256 bytea NOT NULL CHECK (octet_length(sha256) = 32),
    size_bytes bigint NOT NULL CHECK (size_bytes >= 0)
);

CREATE TABLE recording_original_chunks (
    original_key bytea NOT NULL REFERENCES recording_originals ON DELETE CASCADE,
    part bigint NOT NULL CHECK (part >= 0),
    payload bytea NOT NULL,
    PRIMARY KEY (original_key, part)
);

-- Оригинал может находиться на диске или в S3, поэтому здесь нет внешнего
-- ключа на recording_originals. Сохранение оригинала предшествует регистрации.
CREATE TABLE meetings (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id bigint NOT NULL REFERENCES users,
    namespace text COLLATE "C" NOT NULL CHECK (namespace <> ''),
    delivery_hash bytea NOT NULL CHECK (octet_length(delivery_hash) = 32),
    original_key bytea NOT NULL CHECK (octet_length(original_key) = 32),
    sha256 bytea NOT NULL CHECK (octet_length(sha256) = 32),
    size_bytes bigint NOT NULL CHECK (size_bytes > 0),
    format text NOT NULL CHECK (format <> ''),
    created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (owner_id, delivery_hash)
);
CREATE INDEX meetings_owner_created_idx ON meetings (owner_id, created_at DESC, id DESC);

CREATE TABLE processing_tasks (
    meeting_id bigint PRIMARY KEY REFERENCES meetings,
    state text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX processing_tasks_state_created_idx ON processing_tasks (state, created_at, meeting_id);

-- +goose Down
DROP TABLE processing_tasks;
DROP TABLE meetings;
DROP TABLE recording_original_chunks;
DROP TABLE recording_originals;
