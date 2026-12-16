# whisper.cpp

Для локального распознавания [whisper.cpp](https://github.com/ggml-org/whisper.cpp) с моделью [large-v3-turbo](https://huggingface.co/ggerganov/whisper.cpp/tree/main).

**Плюсы.** Аудио остаётся на компьютере. На Mac с Apple Silicon доступно ускорение через Metal.

**Минусы.** Нужно установить `whisper-cli` и отдельно скачать файл модели размером около 2 ГБ.

В `WHISPER_BINARY` укажи путь к `whisper-cli`, в `WHISPER_MODEL` — путь к файлу модели. По умолчанию клиент распознаёт русскую речь. Для другого языка задай `WHISPER_LANGUAGE` (поле `Client.Language` в Go), например `en` для английского.
