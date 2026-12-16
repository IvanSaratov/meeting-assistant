# Помощник для конспектирования встреч

## Запуск через Docker Compose

Запустите Docker и выполните команды в корне проекта.

```sh
export COMPOSE_FILE=infra/compose.yaml
docker compose up -d
```

Чтобы не выполнять `export` в каждом терминале, добавьте `COMPOSE_FILE=infra/compose.yaml` в корневой `.env`. В [примере](.env.example) эта строка уже есть.

Откройте [встречи](http://127.0.0.1:8080), загрузите запись и нажмите «Расшифровать запись». Для первого запуска подойдёт WAV с одним каналом, частотой 16 кГц и глубиной 16 бит.

При первом запуске нужен интернет. Docker скачает зависимости и модель выбранного движка, соберёт сервер и CLI. Compose запустит PostgreSQL и применит миграции. После этого сервер начнёт работу в фоне. Устанавливать Go, Python или модели на компьютер отдельно не нужно.

| Распознавание на CPU | Как выбрать |
|---|---|
| [GigaAM v4 RNN-T](infra/Dockerfile.gigaam) с FFmpeg | По умолчанию. Подходят WAV и MP3. Для некоторых M4A нужна [подготовка файла](infra/README.md#записи-m4a). |
| [whisper.cpp 1.9.6](infra/Dockerfile.whispercpp) с large-v3-turbo | Добавьте `SPEECH_PROVIDER=whispercpp` в `.env` в корне проекта. Модель занимает 1,62 ГБ. |

Чтобы сменить движок, дождитесь окончания обработки встреч, измените `SPEECH_PROVIDER` и снова выполните `docker compose up -d`. Для возврата к GigaAM укажите `gigaam`.

У движков отдельные образы и общий архив встреч. При повторном запуске Compose использует готовый образ. После обновления исходников выполните `docker compose up -d --build` для каждого используемого движка.

**Настройки.** По умолчанию сервер читает [`json.example`](json.example). В корне проекта можно создать [`.env`](.env.example) и указать в нём только те настройки, которые хотите изменить. Чтобы подключить свой JSON, скопируйте `json.example` в `server.json` и добавьте `HTTP_CONFIG=server.json` в `.env`. Значения из `.env` имеют приоритет над JSON. Движок выбирайте в `.env` до сборки образа.

**Выжимка.** Распознавание работает локально без ключей. Для создания выжимок добавьте в `.env` настройки GigaChat и повторите запуск.

```dotenv
LLM_PROVIDER=gigachat
GIGACHAT_AUTHORIZATION_KEY=ваш_ключ
GIGACHAT_SCOPE=GIGACHAT_API_PERS
```

Выберите область доступа своего ключа. Compose передаёт [корневой сертификат Минцифры](infra/gigachat.env) клиенту GigaChat. По команде «Создать выжимку» сервер отправит текст расшифровки в GigaChat. Чтобы отключить выжимки, задайте `LLM_PROVIDER=off` в корневом `.env` и повторите запуск. Флаг Compose `--env-file` не заменяет этот файл для сервера. Не добавляйте `.env` в Git.

**Доступ и данные.** Сервер рассчитан на одного пользователя. Входа по паролю нет. Веб и API доступны на `127.0.0.1:8080`, PostgreSQL доступен только внутри сети Compose. Не открывайте сервис в интернет без защиты доступа. Для другого порта задайте `HTTP_PORT` в `.env`. Свой пароль базы можно задать через `POSTGRES_PASSWORD` до первого запуска.

Встроенный CLI работает в контейнере сервера. Подставьте номер своей встречи.

```sh
docker compose exec httpapi meetings list
docker compose exec httpapi meetings status 1
docker compose exec httpapi meetings get 1
```

Для остановки выполните `docker compose down`. Оригиналы, задачи и тексты по умолчанию хранятся в томе PostgreSQL. Его можно сохранить и при [удалении движка](infra/README.md#удаление-движка).

## Запуск без Docker

Укажите в `DATABASE_URL` подключение к PostgreSQL с применёнными [миграциями](migrations) и запустите HTTP-сервер из корня репозитория.

```sh
DATABASE_URL='postgres://meetings@127.0.0.1:5432/meetings?sslmode=disable' go run ./cmd/httpapi
```

Пароль можно передать через `PGPASSWORD`. Для проверки запуска выполните `curl http://127.0.0.1:8080/health`. Сервер вернёт `ok`.

## Настройки

Сервер и [CLI](cmd/cli/README.md) берут каждое значение из первого источника, где оно задано. Приоритет от высшего к низшему — флаг, переменная окружения, `.env` в каталоге запуска, JSON, значение по умолчанию.

Compose подключает JSON только для чтения. В контейнере адрес сервера, подключение к базе, пути к моделям и каталог для `FILE_STORE=disk` задаются автоматически. После изменения содержимого JSON выполните `docker compose restart httpapi`.

Без Docker укажите файл настроек сервера через `--config` или `HTTP_CONFIG`. У CLI свой [файл JSON](cmd/cli/json.example) и переменная `MEETINGS_CONFIG`. Пути отсчитываются от каталога запуска.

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

При запуске без Docker оба провайдера по умолчанию отключены (`off`). Можно загружать записи и читать готовые результаты. Для локального распознавания выберите [whispercpp](meetings/speech/whispercpp/README.md) или [gigaam](meetings/speech/gigaam/README.md). Для выжимки через GigaChat задайте `LLM_PROVIDER=gigachat`, ключ и соответствующий ему `GIGACHAT_SCOPE`. Сервер передаст в GigaChat текст расшифровки.

Если при запуске без Docker система не доверяет сертификату GigaChat, укажите [корневой сертификат Минцифры](https://developers.sber.ru/docs/ru/gigachat/certificates) в `GIGACHAT_ROOT_CA_PEM`. Для переносов строк в PEM можно использовать `\n`.

Инструкции для [выжимки](meetings/llm/gigachat/prompts/summary.txt), [заметок по фрагментам](meetings/llm/gigachat/prompts/notes.txt) и [объединения заметок](meetings/llm/gigachat/prompts/merge.txt) встраиваются в программу при сборке. После их правки пересоберите сервер.

## Тесты

```sh
go test -race ./...
node --test cmd/ui/*.test.mjs
```

## Подключение к своему проекту

В своём Go-модуле подключите локальную копию библиотеки. В примере оба проекта лежат в одном каталоге.

```sh
go mod edit -replace=github.com/IvanSaratov/meeting-assistant=../meeting-assistant
go get github.com/IvanSaratov/meeting-assistant/meetings/storage/postgres
```
