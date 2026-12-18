# whisper.cpp

[whisper.cpp](https://github.com/ggml-org/whisper.cpp) распознаёт речь локально. Сервер передаёт запись в `whisper-cli` через стандартный ввод. В проекте используется модель [large-v3-turbo](https://huggingface.co/ggerganov/whisper.cpp/blob/0b364b566045a405be7225ee1e415a073e04da77/ggml-large-v3-turbo.bin).

## Установка без Docker на Mac с Apple Silicon

Для сборки потребуются Command Line Tools для Xcode и CMake. Команды ниже соберут [whisper.cpp 1.9.6](https://github.com/ggml-org/whisper.cpp/releases/tag/v1.9.6) с поддержкой Metal и скопируют `whisper-cli` в `~/meeting-asr`.

```sh
(
  set -e
  mkdir -p "$HOME/meeting-asr"
  work=$(mktemp -d)
  echo "Каталог сборки $work"
  cd "$work"
  curl -fL -o whisper.tar.gz https://github.com/ggml-org/whisper.cpp/archive/refs/tags/v1.9.6.tar.gz
  echo '7ab15dc88022d2425ad94dcffd8abbf1b6d7018089b4e48d6b40780738e0b445  whisper.tar.gz' | shasum -a 256 -c -
  tar -xzf whisper.tar.gz
  cmake -S whisper.cpp-1.9.6 -B build -DCMAKE_BUILD_TYPE=Release \
    -DBUILD_SHARED_LIBS=OFF -DGGML_METAL=ON -DGGML_METAL_EMBED_LIBRARY=ON \
    -DWHISPER_BUILD_TESTS=OFF -DWHISPER_CURL=OFF -DGGML_OPENMP=OFF
  cmake --build build --target whisper-cli -j 4
  cp -n build/bin/whisper-cli "$HOME/meeting-asr/"
)
```

После сборки временный каталог можно удалить. Скачайте модель в `~/meeting-asr`. Файл занимает 1,62 ГБ.

```sh
(
  set -e
  cd "$HOME/meeting-asr"
  curl -fL -o ggml-large-v3-turbo.bin.part \
    https://huggingface.co/ggerganov/whisper.cpp/resolve/0b364b566045a405be7225ee1e415a073e04da77/ggml-large-v3-turbo.bin
  echo '1fc70f774d38eb169993ac391eea357ef47c88757ef72ee5943879b7e8e2bc69  ggml-large-v3-turbo.bin.part' | shasum -a 256 -c -
  mv -n ggml-large-v3-turbo.bin.part ggml-large-v3-turbo.bin
)
```

## Проверка распознавания

Выполните команду из корня проекта. FFmpeg сохранит первые 30 секунд [записи встречи](../../../examples/demo-meeting.mp3) в формате WAV с одним каналом, частотой 16 кГц и глубиной 16 бит.

```sh
ffmpeg -n -i examples/demo-meeting.mp3 -t 30 -vn -ar 16000 -ac 1 \
  -c:a pcm_s16le "$HOME/meeting-asr/demo-meeting.wav"
```

Запустите `whisper-cli` с теми же параметрами, которые передаёт [клиент Go](client.go).

```sh
dir="$HOME/meeting-asr"
"$dir/whisper-cli" -m "$dir/ggml-large-v3-turbo.bin" \
  -l ru -f - -np -otxt -of - < "$dir/demo-meeting.wav"
```

Расшифровка появится в терминале. Для английской речи замените `-l ru` на `-l en`.

При [запуске сервера без Docker](../../../README.md#запуск-без-docker) задайте `SPEECH_PROVIDER=whispercpp`. В `WHISPER_BINARY` укажите полный путь к `whisper-cli`, в `WHISPER_MODEL` — к файлу модели. Язык задаёт переменная `WHISPER_LANGUAGE`. По умолчанию сервер распознаёт русскую речь (`ru`).
