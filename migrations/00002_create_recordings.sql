-- +goose Up
-- Сведения об оригинале, если аудио хранится в PostgreSQL.
CREATE TABLE recording_originals (
    original_key bytea PRIMARY KEY CHECK (octet_length(original_key) = 32),
    sha256 bytea NOT NULL CHECK (octet_length(sha256) = 32),
    size_bytes bigint NOT NULL CHECK (size_bytes >= 0)
);

-- Читаем аудио по частям, чтобы не загружать весь файл в память.
CREATE TABLE recording_original_chunks (
    original_key bytea NOT NULL REFERENCES recording_originals ON DELETE CASCADE,
    part bigint NOT NULL CHECK (part >= 0),
    payload bytea NOT NULL,
    PRIMARY KEY (original_key, part)
);

CREATE TABLE meetings (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id bigint NOT NULL REFERENCES users,
    delivery_hash bytea NOT NULL CHECK (octet_length(delivery_hash) = 32),
    -- Оригинал может лежать на диске или в другом месте, поэтому внешнего ключа нет.
    original_key bytea NOT NULL CHECK (octet_length(original_key) = 32),
    sha256 bytea NOT NULL CHECK (octet_length(sha256) = 32),
    size_bytes bigint NOT NULL CHECK (size_bytes > 0),
    format text NOT NULL CHECK (format <> ''),
    created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
    -- У одного владельца один ключ отправки соответствует одной встрече.
    UNIQUE (owner_id, delivery_hash)
);
CREATE INDEX meetings_owner_created_idx ON meetings (owner_id, created_at DESC, id DESC);

-- У каждой встречи своя задача обработки.
CREATE TABLE processing_tasks (
    meeting_id bigint PRIMARY KEY REFERENCES meetings,
    state text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
);
-- Воркер выбирает старейшую задачу в состоянии created.
CREATE INDEX processing_tasks_state_created_idx ON processing_tasks (state, created_at, meeting_id);

-- +goose Down
DROP TABLE processing_tasks;
DROP TABLE meetings;
DROP TABLE recording_original_chunks;
DROP TABLE recording_originals;
