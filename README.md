# Умный помощник для конспектирования встреч

Go-библиотека регистрирует профили, принимает записи встреч и открывает оригинал владельцу по ID встречи. Для оригиналов доступны диск, PostgreSQL и S3. HTTP-сервер предоставляет `GET /health`. [Как подключить библиотеку](meetings/README.md)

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

Для хранения профилей, встреч и задач укажите строку подключения в `GOOSE_DBSTRING`. Примените миграции из корня проекта с помощью [Goose 3.30.2](https://github.com/pressly/goose/releases/tag/v3.30.2).

```sh
export GOOSE_DRIVER=postgres
goose -dir ./migrations validate
goose -dir ./migrations up
goose -dir ./migrations status
```

Откат миграции удаляет созданные ею таблицы вместе с данными.
