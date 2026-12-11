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

## Остановка

```sh
docker compose down
```
