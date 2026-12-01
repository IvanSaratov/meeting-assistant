# Умный помощник для конспектирования встреч

В проекте уже работают HTTP-сервер с проверкой состояния и Go-библиотека для профилей пользователей. [Как подключить библиотеку](meetings/README.md)

## Запуск

Для локального запуска с PostgreSQL и миграциями используйте [Docker Compose](infra/README.md).

Отдельно HTTP-сервер можно запустить из корня репозитория с помощью Go.

```sh
go run ./cmd/httpapi
```

В другом терминале проверьте, что сервер отвечает `ok`.

```sh
curl http://127.0.0.1:8080/health
```

## Unit-тесты

```sh
go test -race ./...
```

## Миграции PostgreSQL

Для хранения профилей укажите строку подключения в `GOOSE_DBSTRING`. Примените миграции из корня проекта с помощью [Goose 3.30.2](https://github.com/pressly/goose/releases/tag/v3.30.2).

```sh
export GOOSE_DRIVER=postgres
goose -dir ./migrations validate
goose -dir ./migrations up
goose -dir ./migrations status
```

Первая миграция создаёт таблицу `users`. Её откат удалит сохранённые профили.
