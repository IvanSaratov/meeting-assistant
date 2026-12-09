-- +goose Up
-- Старый отпечаток включает имя набора. Без исходного ключа отправки
-- его нельзя пересчитать, а при повторе возникла бы вторая встреча.
LOCK TABLE meetings IN ACCESS EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM meetings) THEN
        RAISE EXCEPTION 'Не удалось обновить ключи отправок для существующих встреч'
            USING HINT = 'Подключите новую базу для этой версии. Прежняя база сохраняет встречи и их ID.';
    END IF;
END;
$$;
-- +goose StatementEnd
ALTER TABLE meetings DROP COLUMN namespace;

-- +goose Down
-- NOT NULL разрешает вернуть прежнюю схему только при пустой таблице встреч.
ALTER TABLE meetings ADD COLUMN namespace text COLLATE "C" NOT NULL CHECK (namespace <> '');
