#!/usr/bin/env bash
# Проверка HTTP API в отдельном проекте. Нужны Docker Compose, curl и jq.
set -euo pipefail
cd "$(dirname "$0")"
recording=../meetings/speech/testdata/meeting.txt
tmp=$(mktemp -d "${TMPDIR:-/tmp}/meetings-check-XXXXXXXX")
project=$(basename "$tmp" | tr '[:upper:]' '[:lower:]')

# Исключаем рабочую БД, ключи и локальные модели из проверки.
composeTest() {
    env -i PATH="$PATH" HOME="$HOME" POSTGRES_PORT=0 HTTP_PORT=0 \
        SPEECH_PROVIDER="$speech" LLM_PROVIDER="$llm" WORKER_POLL_INTERVAL=100ms \
        WHISPER_BINARY=/missing/whisper-cli WHISPER_MODEL=/missing/model.bin \
        docker compose --env-file /dev/null -p "$project" -f compose.yaml "$@"
}

cleanup() {
    local status=0
    composeTest down --volumes --rmi local || status=$?
    rm -r "$tmp"
    return "$status"
}

startServer() {
    speech=$1
    llm=$2
    composeTest up -d --wait --wait-timeout 90 httpapi
    base="http://$(composeTest port httpapi 8080)"
}

request() {
    local expected=$1 method=$2 path=$3 code
    shift 3
    code=$(curl -q --noproxy '*' -sS --max-time 10 -o "$tmp/body" -w '%{http_code}' \
        -X "$method" "$base$path" "$@")
    if [[ "$code" != "$expected" ]]; then
        echo "$method $path — ожидали $expected, получили $code" >&2
        exit 1
    fi
}

waitForState() {
    local expected=$1 state
    for i in {1..100}; do
        request 200 GET "$meeting/status"
        state=$(jq -er .state "$tmp/body")
        if [[ "$state" == "$expected" ]]; then return; fi
        if [[ "$state" == failed ]]; then break; fi
        sleep 0.1
    done
    echo "$meeting — ожидали $expected, получили $state" >&2
    exit 1
}

# Указываем несуществующий путь к Whisper, чтобы проверить повтор после сбоя.
speech=whispercpp
llm=test
trap cleanup EXIT
composeTest build httpapi
startServer "$speech" "$llm"
request 200 GET /health
request 200 GET /meetings
jq -e '. == []' "$tmp/body" >/dev/null
request 200 POST /meetings -H 'Idempotency-Key: check' --data-binary "@$recording"
id=$(jq -er .meeting_id "$tmp/body")
meeting="/meetings/$id"
waitForState uploaded
request 409 POST "$meeting/summarize"
jq -e '.error == "transcription_not_ready"' "$tmp/body" >/dev/null
request 202 POST "$meeting/transcribe"
task=$(jq -er .task_id "$tmp/body")
waitForState failed
jq -e --argjson task "$task" '.transcription.task_id == $task and (.error_message | length > 0)' "$tmp/body" >/dev/null

startServer test test
request 202 POST "$meeting/transcribe/retry"
test "$(jq -er .task_id "$tmp/body")" = "$task"
waitForState transcribed
jq -e '.summary.state == "not_started"' "$tmp/body" >/dev/null
request 202 POST "$meeting/summarize"
summaryTask=$(jq -er .task_id "$tmp/body")
test "$summaryTask" != "$task"
waitForState completed
jq -e --argjson task "$task" --argjson summary "$summaryTask" \
    '.transcription.task_id == $task and .summary.task_id == $summary' "$tmp/body" >/dev/null
for result in transcript summary; do
    request 200 GET "$meeting/$result"
    test -s "$tmp/body"
    cp "$tmp/body" "$tmp/$result"
done
if cmp -s "$tmp/transcript" "$tmp/summary"; then
    echo "Расшифровка и выжимка контрольной встречи совпали" >&2
    exit 1
fi

startServer off off
request 200 POST /meetings -H 'Idempotency-Key: second' --data-binary 'second'
newID=$(jq -er .meeting_id "$tmp/body")
test "$newID" != "$id"

request 200 GET "$meeting/original"
cmp "$recording" "$tmp/body"
request 200 GET "/meetings/$newID/original"
printf '%s' second | cmp - "$tmp/body"
for result in transcript summary; do
    request 200 GET "$meeting/$result"
    cmp "$tmp/$result" "$tmp/body"
done
request 503 POST "/meetings/$newID/transcribe"
jq -e '.error == "provider_disabled"' "$tmp/body" >/dev/null
missing="/meetings/$((newID + 1))"
request 404 GET "$missing/original"
for action in transcribe transcribe/retry summarize summarize/retry; do
    request 404 POST "$missing/$action"
    jq -e '.error == "meeting_not_found"' "$tmp/body" >/dev/null
done
request 200 GET /meetings
jq -e --argjson id "$id" --argjson new "$newID" --argjson task "$task" --argjson summary "$summaryTask" '
    length == 2 and
    any(.[]; .meeting_id == $id and .state == "completed" and
        .transcription.task_id == $task and .summary.task_id == $summary) and
    any(.[]; .meeting_id == $new and .state == "uploaded")
' "$tmp/body" >/dev/null
echo "Проверка HTTP API пройдена. Встречи $id и $newID, оригиналы и результаты сохранены."
