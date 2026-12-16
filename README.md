# Помощник для конспектирования встреч


## Запуск

Укажите в `DATABASE_URL` подключение к PostgreSQL с применёнными [миграциями](migrations) и запустите HTTP-сервер из корня репозитория.

```sh
DATABASE_URL='postgres://meetings@127.0.0.1:5432/meetings?sslmode=disable' go run ./cmd/httpapi
```

Пароль можно передать через `PGPASSWORD`. Для проверки запуска выполните `curl http://127.0.0.1:8080/health`. Сервер вернёт `ok`.

## Настройки

Сервер и [CLI](cmd/cli/README.md) берут каждое значение из первого источника, где оно задано. Приоритет от высшего к низшему — флаг, переменная окружения, `.env` в каталоге запуска, JSON, значение по умолчанию.

Для сервера есть [пример .env](.env.example) и [пример JSON](json.example). Файл JSON читается только при указании `--config` или `HTTP_CONFIG`. У CLI свой [файл JSON](cmd/cli/json.example) и переменная `MEETINGS_CONFIG`. Пути отсчитываются от каталога запуска. После изменения настроек перезапустите сервер.

```sh
go run ./cmd/httpapi --config json.example --recording-max-mb 512 --speech-timeout 1h --llm-timeout 4m
go run ./cmd/httpapi --help
```

Имена настроек сервера соответствуют друг другу во всех трёх вариантах.

| Окружение или .env | Поле JSON | Флаг |
|---|---|---|
| `GIGACHAT_MODEL` | `gigachat_model` | `--gigachat-model` |
| `GIGACHAT_SCOPE` | `gigachat_scope` | `--gigachat-scope` |
| `LOG_LEVEL` | `log_level` | `--log-level` |
| `RECORDING_MAX_MB` | `recording_max_mb` | `--recording-max-mb` |

- Если основные настройки лежат в JSON, оставьте в `.env` только секреты и нужные переопределения. Даже пустое значение в окружении или `.env` перекрывает поле JSON.
- Только через окружение и `.env` задаются `PGPASSWORD`, `GIGACHAT_AUTHORIZATION_KEY`, `S3_ACCESS_KEY_ID`, `S3_SECRET_ACCESS_KEY` и `S3_SESSION_TOKEN`. В JSON и флагах укажите URL PostgreSQL без пароля.
- Время задавайте с единицами, например `5s`, `4m`, `1h`, `1m30s` или `250ms`. Интервалы обновления веб-интерфейса должны быть от 1 до 2 147 483 647 мс.
- Лимит записи по умолчанию — 256 МиБ. Для старых конфигураций поддерживается `RECORDING_MAX_BYTES` в байтах. При переходе замените `RECORDING_MAX_BYTES=268435456` на `RECORDING_MAX_MB=256`.
- Журнал сервера пишется в stderr в формате JSON. Уровни — `debug`, `info` (по умолчанию), `warn` и `error`.

### Распознавание и выжимка

По умолчанию оба провайдера отключены (`off`). Можно загружать записи и читать готовые результаты. Для локального распознавания выберите [whispercpp](meetings/speech/whispercpp/README.md) или [gigaam](meetings/speech/gigaam/README.md). Для выжимки через GigaChat задайте `LLM_PROVIDER=gigachat`, ключ и соответствующий ему `GIGACHAT_SCOPE`. Сервер передаст в GigaChat текст расшифровки.

Инструкции для [выжимки](meetings/llm/gigachat/prompts/summary.txt), [заметок по фрагментам](meetings/llm/gigachat/prompts/notes.txt) и [объединения заметок](meetings/llm/gigachat/prompts/merge.txt) встраиваются в программу при сборке. После их правки пересоберите сервер.

### Проверка без моделей и ключей

Для проверки используйте отдельную базу PostgreSQL с применёнными миграциями. Укажите её адрес в `DATABASE_URL` и запустите сервер из корня проекта.

```sh
go run ./cmd/httpapi --speech-provider test --llm-provider test
```

В другом терминале загрузите контрольный файл.

```sh
go run ./cmd/cli load meetings/speech/testdata/meeting.txt
```

Откройте [веб-интерфейс](http://127.0.0.1:8080), выберите встречу с полученным ID и запустите расшифровку. После её завершения создайте выжимку.

`SPEECH_PROVIDER=test` проверяет, что исходный файл побайтно совпадает с [образцом](meetings/speech/testdata/meeting.txt), и возвращает готовую расшифровку. `LLM_PROVIDER=test` выдаёт готовую выжимку только для этой расшифровки. При других входных данных соответствующая задача завершится с ошибкой. Оба тестовых клиента работают без внешних API.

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
