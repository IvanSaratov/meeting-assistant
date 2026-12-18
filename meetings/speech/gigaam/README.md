# GigaAM

[GigaAM](https://github.com/salute-developers/GigaAM) распознаёт речь локально. По умолчанию используется модель v4 RNN-T (`v4_rnnt`). Для длинных записей GigaAM сам выделяет фрагменты речи и объединяет их в одну расшифровку.

## Установка без Docker на Mac с Apple Silicon

Потребуются `uv`, Git и FFmpeg. Выполните команды из корня проекта. Они создадут каталог `~/meeting-asr/gigaam` для скрипта и его окружения.

```sh
(
  set -e
  dir="$HOME/meeting-asr/gigaam"
  mkdir -p "$HOME/meeting-asr"
  mkdir -m 700 "$dir"
  uv venv --python 3.12 "$dir/env"
  uv pip install --python "$dir/env/bin/python" torch==2.15.0 torchaudio==2.11.1 \
    'gigaam[torch] @ git+https://github.com/salute-developers/GigaAM.git@323ca6982c2238f9a7dd728e769dce09e1bcb908'
  install -m 700 meetings/speech/gigaam/transcribe "$dir/transcribe"
)
```

Если окружение уже установлено, достаточно обновить [скрипт transcribe](transcribe). Он ищет `env/bin/python` рядом с собой.

```sh
install -m 700 meetings/speech/gigaam/transcribe "$HOME/meeting-asr/gigaam/transcribe"
```

## Проверка распознавания

Сервер передаёт запись скрипту через стандартный ввод. Чтобы проверить распознавание на [примере встречи](../../../examples/demo-meeting.mp3), выполните команду из корня проекта.

```sh
"$HOME/meeting-asr/gigaam/transcribe" - < examples/demo-meeting.mp3
```

При первом запуске нужен интернет. Скрипт скачает модель и детектор речи в `~/meeting-asr/gigaam/.cache/gigaam`. Готовая расшифровка появится в терминале.

При ручном запуске вместо `-` можно указать путь к файлу. Следом можно передать устройство, имя модели и каталог кэша. В этом примере запись обрабатывается на CPU.

```sh
"$HOME/meeting-asr/gigaam/transcribe" examples/demo-meeting.mp3 cpu
```

Если скрипт читает M4A по пути к файлу, но не может распознать ту же запись через стандартный ввод, [перенесите служебные данные в начало файла](../../../infra/README.md#записи-m4a).
