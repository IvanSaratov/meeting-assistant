# Локальный запуск

Все команды выполняются из `infra/`. Нужен Docker с Compose v2.

```sh
docker compose up --build --wait
docker compose ps -a
curl http://127.0.0.1:8080/health
```

Compose запускает PostgreSQL, применяет SQL из `../migrations/` через Goose и поднимает HTTP-сервер. После миграций контейнер `migrate` завершается с кодом 0. Сервер пока отвечает на `GET /health`, а профили доступны через [Go-библиотеку](../meetings/README.md).

База доступна на `127.0.0.1:5432`. Имя базы, пользователь и локальный пароль по умолчанию — `meetings`. Порты можно задать через `HTTP_PORT` и `POSTGRES_PORT`, пароль — через `POSTGRES_PASSWORD` при первом запуске с новым томом.

## Unit-тесты

```sh
docker compose run --rm --build unit
```

Команда собирает текущий код и запускает `go test -race` в отдельном контейнере без сети и базы данных.

## Остановка

```sh
docker compose down
```

Данные PostgreSQL сохраняются в томе `postgres-data` до следующего запуска.
