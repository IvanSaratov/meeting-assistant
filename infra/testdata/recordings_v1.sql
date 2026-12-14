-- Тестовые встречи и задачи для проверки миграции.

BEGIN;
SET LOCAL TIME ZONE 'UTC';

DO $$
BEGIN
    IF EXISTS (SELECT FROM meetings) OR EXISTS (SELECT FROM recording_originals) THEN
        RAISE EXCEPTION 'expected an empty recordings database';
    END IF;
END $$;

-- Как в AcceptRecording, ключ файла — SHA-256 ключа доставки.
CREATE TEMP TABLE examples ON COMMIT DROP AS
SELECT id,
       'delivery-' || id AS delivery_key,
       sha256(convert_to('delivery-' || id, 'UTF8')) AS original_key,
       convert_to('recording-' || id, 'UTF8') AS payload,
       timestamptz '2026-12-01 09:00+00' + (id - 101) * interval '1 day' AS created_at
FROM generate_series(101, 107) AS ids(id);

INSERT INTO recording_originals (original_key, sha256, size_bytes)
SELECT original_key, sha256(payload), octet_length(payload) FROM examples;

INSERT INTO recording_original_chunks (original_key, part, payload)
SELECT original_key, 0, payload FROM examples;

INSERT INTO meetings (id, original_key, sha256, size_bytes, created_at)
OVERRIDING SYSTEM VALUE
SELECT id, original_key, sha256(payload), octet_length(payload), created_at FROM examples;
ALTER TABLE meetings ALTER COLUMN id RESTART WITH 108;

-- При обычной вставке триггер заменил бы исторические даты и NULL датой создания.
ALTER TABLE processing_tasks DISABLE TRIGGER processing_tasks_state_changed_at;
INSERT INTO processing_tasks (meeting_id, state, created_at, state_changed_at, error_message)
SELECT id, state, created_at, created_at + elapsed, error_message
FROM examples
JOIN (VALUES
    (102, 'created',      interval '0 minutes', NULL),
    (103, 'processing',   interval '1 minute',  NULL),
    (104, 'failed',       NULL,                 'Распознавание недоступно'),
    (105, 'transcribed',  interval '2 minutes', NULL),
    (106, 'summarized',   interval '3 minutes', NULL),
    (107, 'completed',    interval '4 minutes', NULL)
) AS tasks(id, state, elapsed, error_message) USING (id);
ALTER TABLE processing_tasks ENABLE TRIGGER processing_tasks_state_changed_at;

-- После перехода 101 и 102 должны остаться без задач, 103 — ждать ручного
-- повтора после прерывания, 104 — сохранить ошибку и неизвестную дату.
-- У 105–107 есть только оригиналы. Готовность текста требует читаемого объекта.
SELECT m.id, e.delivery_key, encode(m.original_key, 'hex') AS original_key,
       encode(m.sha256, 'hex') AS sha256, m.created_at, t.state, t.state_changed_at, t.error_message
FROM meetings m
JOIN examples e ON e.id = m.id
LEFT JOIN processing_tasks t ON t.meeting_id = m.id
ORDER BY m.id;

COMMIT;
