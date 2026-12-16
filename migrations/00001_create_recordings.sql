-- +goose Up
-- В режиме FILE_STORE=postgres здесь хранятся сведения об аудио и текстах.
CREATE TABLE recording_originals (
    original_key bytea PRIMARY KEY CHECK (octet_length(original_key) = 32),
    sha256 bytea NOT NULL CHECK (octet_length(sha256) = 32),
    size_bytes bigint NOT NULL CHECK (size_bytes >= 0)
);

-- Читаем файл по частям, чтобы не держать его целиком в памяти.
CREATE TABLE recording_original_chunks (
    original_key bytea NOT NULL REFERENCES recording_originals ON DELETE CASCADE,
    part bigint NOT NULL CHECK (part >= 0),
    payload bytea NOT NULL,
    PRIMARY KEY (original_key, part)
);

CREATE TABLE meetings (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- Внешнего ключа на recording_originals нет, поскольку файл может лежать на диске или в S3.
    original_key bytea NOT NULL UNIQUE CHECK (octet_length(original_key) = 32),
    sha256 bytea NOT NULL CHECK (octet_length(sha256) = 32),
    size_bytes bigint NOT NULL CHECK (size_bytes > 0),
    created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX meetings_created_idx ON meetings (created_at DESC, id DESC);

-- При повторе операции используем ту же строку и сохраняем ID задачи.
CREATE TABLE processing_tasks (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    meeting_id bigint NOT NULL REFERENCES meetings,
    operation text NOT NULL CHECK (operation IN ('transcribe', 'summarize')),
    state text NOT NULL,
    attempt bigint NOT NULL DEFAULT 0 CHECK (attempt >= 0),
    result_key bytea CHECK (octet_length(result_key) = 32),
    created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
    state_changed_at timestamptz,
    error_message text,
    CHECK (
        state IN ('created', 'processing', 'failed')
        OR (operation = 'transcribe' AND state = 'transcribed')
        OR (operation = 'summarize' AND state = 'summarized')
    ),
    CHECK ((state IN ('transcribed', 'summarized')) = (result_key IS NOT NULL)),
    UNIQUE (meeting_id, operation)
);
-- Воркер выбирает старейшую задачу в состоянии created.
CREATE INDEX processing_tasks_state_created_idx ON processing_tasks (state, created_at, id);

-- +goose StatementBegin
CREATE FUNCTION set_task_state_changed_at() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        NEW.state_changed_at := NEW.created_at;
    ELSIF NEW.state IS DISTINCT FROM OLD.state THEN
        NEW.state_changed_at := clock_timestamp();
    ELSE
        NEW.state_changed_at := OLD.state_changed_at;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER processing_tasks_state_changed_at
    BEFORE INSERT OR UPDATE OF state, state_changed_at ON processing_tasks
    FOR EACH ROW EXECUTE FUNCTION set_task_state_changed_at();

-- +goose Down
DROP TABLE processing_tasks;
DROP FUNCTION set_task_state_changed_at();
DROP TABLE meetings;
DROP TABLE recording_original_chunks;
DROP TABLE recording_originals;
