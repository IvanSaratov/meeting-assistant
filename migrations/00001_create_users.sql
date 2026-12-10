-- +goose Up
CREATE TABLE users (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source text COLLATE "C" NOT NULL CHECK (source <> ''),
    external_id text COLLATE "C" NOT NULL CHECK (external_id <> ''),
    created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
    -- Один и тот же внешний ID может встречаться в разных сервисах.
    CONSTRAINT users_source_external_id_key UNIQUE (source, external_id)
);

-- +goose Down
DROP TABLE users;
