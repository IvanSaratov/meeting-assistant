# Помощник для конспектирования встреч


## Запуск

Укажите в `DATABASE_URL` подключение к PostgreSQL с применёнными [миграциями](migrations) и запустите HTTP-сервер из корня репозитория.

```sh
DATABASE_URL='postgres://meetings@127.0.0.1:5432/meetings?sslmode=disable' go run ./cmd/httpapi
```

Пароль можно передать через `PGPASSWORD`. Для проверки запуска выполните `curl http://127.0.0.1:8080/health`. Сервер вернёт `ok`.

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
