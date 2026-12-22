# Docker Compose

## Запуск

Запустите Docker и выполните команды в корне проекта.

```sh
export COMPOSE_FILE=infra/compose.yaml
docker compose up -d
docker compose ps --all
```

Команда `docker compose ps --all` покажет состояние всех трёх сервисов из [compose.yaml](compose.yaml).

| Сервис | Что делает |
|---|---|
| `postgres` | Запускает PostgreSQL. База доступна только внутри сети Compose. |
| `migrate` | Применяет [миграции](../migrations) через Goose и завершает работу. Статус `Exited (0)` означает, что миграции прошли успешно. |
| `httpapi` | После применения миграций запускает сервер с веб-интерфейсом и фоновыми обработчиками. В этом же контейнере установлен [CLI](../cmd/cli/README.md). |

Откройте [список встреч](http://127.0.0.1:8080/). Если сервер не запустился, посмотрите последние сообщения в журналах.

```sh
docker compose logs --tail=50 postgres migrate httpapi
```

## Настройки

Скопируйте нужные строки из [.env.example](../.env.example) в `.env` в корне проекта. Строка `COMPOSE_FILE=infra/compose.yaml` заменит команду `export` в новых терминалах. После изменения настроек выполните `docker compose up -d`.

| Переменная | Для чего нужна | По умолчанию |
|---|---|---|
| `HTTP_PORT` | Порт на компьютере. В контейнере сервер всегда слушает порт 8080. | `8080` |
| `POSTGRES_PASSWORD` | Пароль пользователя `meetings`. Задайте его до первого запуска с пустым томом. | `meetings` |
| `SPEECH_PROVIDER` | Выбор образа с движком распознавания | `gigaam` |
| `FILE_STORE` | Хранилище оригиналов, расшифровок и выжимок | `postgres` |

Если запускаете Compose через `-f` и храните настройки в корневом `.env`, укажите оба файла. Так Compose прочитает `HTTP_PORT` и `SPEECH_PROVIDER` из `.env` до запуска контейнеров.

```sh
docker compose --env-file .env -f infra/compose.yaml up -d
```

Сам сервер получает настройки из корневого `.env` и сертификат для GigaChat из [gigachat.env](gigachat.env). Флаг `--env-file` не меняет список этих файлов. Значения из раздела `environment` сервиса `httpapi` имеют приоритет. Поэтому локальные пути к моделям из `.env` не заменяют пути внутри контейнера.

## Как сменить движок

Оба движка работают на CPU. Для каждого из них Docker собирает отдельный образ.

| `SPEECH_PROVIDER` | Модель | Образ |
|---|---|---|
| [gigaam](Dockerfile.gigaam) | GigaAM v4 RNN-T | `meeting-assistant-server-gigaam` |
| [whispercpp](Dockerfile.whispercpp) | whisper.cpp с large-v3-turbo | `meeting-assistant-server-whispercpp` |

Дождитесь завершения текущих задач и измените `SPEECH_PROVIDER` в `.env`. Например, для перехода на Whisper укажите `SPEECH_PROVIDER=whispercpp`. Проверьте, какой образ выбрал Compose, и примените настройки.

```sh
docker compose config --images
docker compose up -d
```

После изменения исходного кода выполните `docker compose up -d --build`. Команда пересоберёт образ выбранного движка.

## Где хранятся встречи

Сведения о встречах, очередь задач и звуковые волны хранятся в PostgreSQL в томе `postgres-data`. Место хранения оригиналов и текстов зависит от `FILE_STORE`.

- `postgres` — в той же базе PostgreSQL.
- `disk` — в томе `meeting-files`, подключённом к `/var/lib/meetings` в контейнере.
- `s3` — в S3-совместимом хранилище. Параметры подключения приведены в [.env.example](../.env.example).

При смене движка архив сохраняется. Если изменить `FILE_STORE`, файлы останутся в прежнем хранилище. Переносить их нужно отдельно.

Если после перезапуска список встреч пуст, проверьте имя проекта Compose. По умолчанию это `meeting-assistant-server`. При другом имени Compose подключит другие тома.

Для остановки выполните `docker compose down`. Не добавляйте `-v`, если хотите сохранить архив. Этот флаг удаляет тома с данными.

## Записи M4A

Основной процесс GigaAM читает временный файл. При параллельной обработке дополнительные процессы получают запись через стандартный ввод. Если служебные данные M4A находятся в конце файла, FFmpeg может не прочитать такую запись из потока. При наличии FFmpeg на компьютере перенесите эти данные в начало без перекодирования и загрузите новый файл.

```sh
ffmpeg -n -i meeting.m4a -c copy -movflags +faststart meeting-ready.m4a
```

## Удаление движка

Эти команды остановят сервисы и удалят образ Whisper. Тома с данными сохранятся.

```sh
docker compose down
docker image rm meeting-assistant-server-whispercpp
```

Для GigaAM укажите `meeting-assistant-server-gigaam`. Если меняли имя проекта Compose, подставьте его вместо `meeting-assistant-server`. Когда вы снова выберете этот движок, Compose соберёт недостающий образ. Слои сборки могут остаться в кэше Docker.

## Запуск образа без Compose

Подготовьте доступную из контейнера базу PostgreSQL и примените [миграции](../migrations). При запуске через `docker run` передайте `DATABASE_URL` и соответствующий образу `SPEECH_PROVIDER` через `-e`. Пути к движку и модели уже заданы в образе.

Для доступа с компьютера добавьте `-e HTTP_ADDR=:8080 -p 127.0.0.1:8080:8080`. Веб-интерфейс и API будут доступны только на локальном адресе.
