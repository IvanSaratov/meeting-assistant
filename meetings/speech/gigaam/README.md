# GigaAM

Для локального распознавания [GigaAM v4 RNN-T](https://github.com/salute-developers/GigaAM#model-inference) (`v4_rnnt`).

**Плюсы.** Модель распознаёт русскую и английскую речь и расставляет знаки препинания. Для длинных записей библиотека сама выделяет фрагменты речи.

**Минусы.** Для запуска из Go нужны отдельное окружение с Python и PyTorch, а также FFmpeg.

## Запуск

Помести [скрипт transcribe](transcribe) рядом с каталогом `env`, где установлен [GigaAM с PyTorch](https://github.com/salute-developers/GigaAM#setup). В `Client.Binary` укажи путь к исполняемому скрипту. При первом запуске модели сохраняются в `.cache/gigaam` рядом с ним.

```sh
./transcribe - < meeting.wav
```

Для ручного запуска можно передать путь к записи и устройство, например `./transcribe meeting.wav cpu`. По умолчанию скрипт выбирает MPS, если он доступен, иначе CPU.
