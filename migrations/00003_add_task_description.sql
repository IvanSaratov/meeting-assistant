-- +goose Up
-- У старых результатов оба поля остаются NULL до заполнения описаний.
ALTER TABLE processing_tasks
    ADD COLUMN description text CHECK (description IS NULL OR result_key IS NOT NULL),
    ADD COLUMN description_limit bigint CHECK (description_limit > 0),
    ADD CHECK ((description IS NULL) = (description_limit IS NULL));

-- +goose Down
ALTER TABLE processing_tasks
    DROP COLUMN description_limit,
    DROP COLUMN description;
