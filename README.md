# Помощник для конспектирования встреч


## Запуск

Как пример запуска частной реализции клиента на HTTP.

```sh
go run ./cmd/httpapi
```

Так же есть пример запуска наDocker Compose. Он поднимет PostgreSQL, применит миграции и запустит тот же HTTP-сервер.

```sh
docker compose -f infra/compose.yaml up --build --wait
```

По умолчанию PostgreSQL доступен на `127.0.0.1:5432`. Имя базы, пользователь и пароль для локального запуска — `meetings`. Порты задаются через `HTTP_PORT` и `POSTGRES_PORT`, пароль при первом запуске — через `POSTGRES_PASSWORD`. [Подробнее о Compose](infra/README.md)

## Тесты

Тесты запускаются из корня репозитория.

```sh
go test -race ./...
```

## Подключение к своему проекту

В своём Go-модуле подключите локальную копию библиотеки. В примере оба проекта лежат в одном каталоге.

```sh
go mod edit -replace=github.com/IvanSaratov/meeting-assistant=../meeting-assistant
go get github.com/IvanSaratov/meeting-assistant/meetings/storage/postgres
```
