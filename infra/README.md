# Docker Compose

В [Compose](compose.yaml) параметр `SPEECH_PROVIDER` выбирает [Dockerfile.gigaam](Dockerfile.gigaam) или [Dockerfile.whispercpp](Dockerfile.whispercpp). Каждый образ содержит HTTP-сервер с веб-интерфейсом, CLI и один движок распознавания.

Запускайте Compose из корня проекта с `COMPOSE_FILE=infra/compose.yaml` в окружении или в [корневом `.env`](../.env.example). Если указываете файл через `-f`, передайте и `--env-file .env`, чтобы Compose взял из него `HTTP_PORT` и `SPEECH_PROVIDER` при выборе порта и образа.

Пути к движку и модели заданы в окружении образа. Compose повторно задаёт их в `environment`, чтобы локальные пути из корневого `.env` не заменили пути внутри контейнера.

При запуске образа напрямую передайте `DATABASE_URL` и `SPEECH_PROVIDER` через `docker run -e`. Для доступа с хоста задайте `HTTP_ADDR=:8080` и опубликуйте порт только на локальном адресе через `-p 127.0.0.1:8080:8080`.

## Звуковая волна

После загрузки сервер строит волну для моно- и стереозаписей WAV (PCM), MP3 и M4A (AAC-LC). Декодеры написаны на Go. Один фоновый обработчик работает независимо от пула расшифровки и выжимки. Для оригиналов из PostgreSQL и S3 в `RECORDING_TEMP_DIR` должно хватать места ещё на одну запись.

Перед запуском новой версии примените [миграцию 00002](../migrations/00002_create_meeting_waveforms.sql). В Compose это делает сервис `migrate`. Старые встречи сохраняют обычную шкалу. Чтобы построить волну для выбранных старых записей, подставьте их ID в запрос и выполните его в базе встреч.

```sql
INSERT INTO meeting_waveforms (meeting_id, state)
SELECT id, 'pending' FROM meetings WHERE id IN (12, 15)
ON CONFLICT DO NOTHING;
```

Сервер прочитает каждый добавленный оригинал целиком. Запрос не затрагивает готовые волны, расшифровки и выжимки.

## Записи M4A

Сервер передаёт запись в GigaAM через стандартный ввод. Если служебные данные M4A находятся в конце файла, FFmpeg может не прочитать такую запись из потока. При наличии FFmpeg на компьютере перенесите эти данные в начало без перекодирования и загрузите новый файл.

```sh
ffmpeg -n -i meeting.m4a -c copy -movflags +faststart meeting-ready.m4a
```

## Удаление движка

Выполните команды в корне проекта. Они остановят сервер и удалят образ Whisper.

```sh
export COMPOSE_FILE=infra/compose.yaml
docker compose down
docker image rm meeting-assistant-server-whispercpp
```

Образ GigaAM называется `meeting-assistant-server-gigaam`. В названии образа и томов используется имя проекта Compose. Если вы его меняли, подставьте своё имя вместо `meeting-assistant-server`.

Не добавляйте `-v` к `down`. Этот флаг удалит тома с данными. Обычный `down` сохраняет их. При следующем `docker compose up -d` Compose соберёт отсутствующий образ и подключит те же тома. Слои сборки могут остаться в кэше Docker.
