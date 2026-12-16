# Docker Compose

В [Compose](compose.yaml) параметр `SPEECH_PROVIDER` выбирает [Dockerfile.gigaam](Dockerfile.gigaam) или [Dockerfile.whispercpp](Dockerfile.whispercpp). Каждый образ содержит HTTP-сервер с веб-интерфейсом, CLI и один движок распознавания.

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
