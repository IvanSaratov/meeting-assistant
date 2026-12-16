# Локальный запуск

Все команды выполняются из `infra/`.

```sh
docker compose up --build --wait
docker compose ps -a
curl http://127.0.0.1:8080/health
```

Compose запускает PostgreSQL, применяет SQL из `../migrations/` через Goose и поднимает HTTP-сервер после успешных миграций. На запрос к `/health` сервер отвечает `ok`.

База доступна на `127.0.0.1:5432`. Имя базы, пользователь и локальный пароль по умолчанию — `meetings`. Порты можно задать через `HTTP_PORT` и `POSTGRES_PORT`, пароль — через `POSTGRES_PASSWORD` при первом запуске с новым томом.

Внутри Compose HTTP-сервер подключается к базе по адресу из `DATABASE_URL`. Goose и сервер получают пароль через `PGPASSWORD`.

Чтобы передать настройки из корневого [`.env`](../.env.example), выполните из `infra/` команду `docker compose --env-file ../.env up --build --wait`. Переменные окружения имеют приоритет. Для связи внутри сети Compose задаёт свои `HTTP_ADDR`, `DATABASE_URL` и `PGPASSWORD`. За порт на хосте отвечает `HTTP_PORT`, за пароль базы — `POSTGRES_PASSWORD`.

В режиме `FILE_STORE=disk` Compose задаёт `FILE_STORE_DIR=/var/lib/meetings` и сохраняет файлы в томе `meeting-files`. Остальные пути должны работать внутри контейнера. В образе нет локальных движков распознавания с Mac. Для [проверки на контрольном файле](../README.md#проверка-без-моделей-и-ключей) используйте `SPEECH_PROVIDER=test` и `LLM_PROVIDER=test`.

Чтобы загрузить настройки из JSON, подключите файл к контейнеру только для чтения. Например, сохраните в `infra/compose.override.yaml` следующие настройки для [примера из корня проекта](../json.example).

```yaml
services:
  httpapi:
    volumes:
      - ../json.example:/etc/meetings.json:ro
    command: ["--config", "/etc/meetings.json"]
```

Вместо `--config` можно передать `HTTP_CONFIG` с путём внутри контейнера. Значения переменных окружения контейнера имеют приоритет над JSON.

## Остановка

```sh
docker compose down
```
