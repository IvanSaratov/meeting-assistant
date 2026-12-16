#!/usr/bin/env bash
# Останавливаем только PostgreSQL одноразового проекта Compose.
set -euo pipefail
cd "$(dirname "$0")"
source ./check-common.sh recovery

transcribe() {
    request 200 POST /meetings -H "Idempotency-Key: $1" --data-binary "@$recording"
    id=$(jq -er .meeting_id "$tmp/body")
    meeting="/meetings/$id"
    request 202 POST "$meeting/transcribe"
    task=$(jq -er .task_id "$tmp/body")
}

processInfo() {
    env -i PATH="$PATH" HOME="$HOME" docker inspect \
        -f '{{.Id}} {{.State.StartedAt}} {{.RestartCount}}' "$(composeTest ps -q httpapi)"
}

outage() {
    before=$(processInfo)
    echo "Контейнер HTTP, время запуска и число перезапусков — $before"
    composeTest stop postgres
    sleep 2
    request 200 GET /health
    request 503 GET /meetings
    jq -e '.error == "database_unavailable"' "$tmp/body" >/dev/null
    composeTest up --wait --wait-timeout 60 postgres
}

checkProcess() {
    if [[ "$(processInfo)" != "$before" ]]; then
        echo "Во время сбоя сервер перезапустился" >&2
        exit 1
    fi
}

composeTest up --build --wait --wait-timeout 90 httpapi
base="http://$(composeTest port httpapi 8080)"
transcribe ready
waitForState transcribed
request 202 POST "$meeting/summarize"
waitForState completed
for result in transcript summary; do
    request 200 GET "$meeting/$result"
    test -s "$tmp/body"
    cp "$tmp/body" "$tmp/$result"
done

outage
request 200 GET /meetings
jq -e --argjson id "$id" 'any(.[]; .meeting_id == $id and .state == "completed")' "$tmp/body" >/dev/null
for result in transcript summary; do
    request 200 GET "$meeting/$result"
    cmp "$tmp/$result" "$tmp/body"
done
transcribe next
waitForState transcribed
checkProcess

# Первый обработчик ждёт в скрипте, второй обнаружит сбой при опросе очереди.
cat > "$tmp/transcribe" <<'SCRIPT'
#!/bin/sh
set -eu
cat >/dev/null
printf x >> /tmp/calls
if [ "$(cat /tmp/calls)" = x ]; then
    sleep 60
    touch /tmp/finished
fi
echo "Готово"
SCRIPT
chmod 755 "$tmp/transcribe"
cat > "$tmp/slow.yaml" <<YAML
services:
  httpapi:
    environment:
      SPEECH_PROVIDER: gigaam
      GIGAAM_BINARY: /test-transcribe
      WORKER_CONCURRENCY: 2
    volumes:
      - "$tmp/transcribe:/test-transcribe:ro"
YAML
composeTest -f "$tmp/slow.yaml" up --no-deps --wait --wait-timeout 60 httpapi
base="http://$(composeTest port httpapi 8080)"
transcribe interrupted
waitForState processing
composeTest exec -T httpapi timeout 10 sh -c 'until test -s /tmp/calls; do sleep 0.1; done'
outage
waitForState failed
jq -e --argjson task "$task" '.transcription.task_id == $task and .error_message == "Обработка прервана"' "$tmp/body" >/dev/null
composeTest exec -T httpapi sh -c 'test ! -f /tmp/finished && test "$(cat /tmp/calls)" = x'
request 202 POST "$meeting/transcribe/retry"
test "$(jq -er .task_id "$tmp/body")" = "$task"
waitForState transcribed
test "$(composeTest exec -T httpapi cat /tmp/calls)" = xx
checkProcess
echo "После обоих отключений PostgreSQL очередь возобновила работу. Задача $task завершена после ручного повтора."
