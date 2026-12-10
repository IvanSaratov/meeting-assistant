-- +goose Up
ALTER TABLE processing_tasks
    ADD COLUMN state_changed_at timestamptz,
    ADD COLUMN error_message text;

-- У старых задач время смены статуса известно только для created.
UPDATE processing_tasks SET state_changed_at = created_at WHERE state = 'created';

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

-- После создания задачи время меняется только при смене статуса.
CREATE TRIGGER processing_tasks_state_changed_at
    BEFORE INSERT OR UPDATE OF state, state_changed_at ON processing_tasks
    FOR EACH ROW EXECUTE FUNCTION set_task_state_changed_at();

-- +goose Down
DROP TRIGGER processing_tasks_state_changed_at ON processing_tasks;
DROP FUNCTION set_task_state_changed_at();
ALTER TABLE processing_tasks
    DROP COLUMN error_message,
    DROP COLUMN state_changed_at;
