#!/usr/bin/env bash
# Общий стенд для check-http.sh и check-recovery.sh.
recording=../meetings/speech/testdata/meeting.txt
speech=test
llm=test
tmp=$(mktemp -d "${TMPDIR:-/tmp}/meetings-${1:?}-XXXXXXXX")
project=$(basename "$tmp" | tr '[:upper:]' '[:lower:]')

# Исключаем рабочую БД, ключи и локальные модели из проверки.
composeTest() {
    env -i PATH="$PATH" HOME="$HOME" POSTGRES_PORT=0 HTTP_PORT=0 \
        SPEECH_PROVIDER="$speech" LLM_PROVIDER="$llm" WORKER_POLL_INTERVAL=100ms \
        WHISPER_BINARY=/missing/whisper-cli WHISPER_MODEL=/missing/model.bin \
        docker compose --env-file /dev/null -p "$project" -f compose.yaml "$@" </dev/null
}

cleanup() {
    local status=0
    composeTest down --volumes --rmi local || status=$?
    rm -r "$tmp"
    return "$status"
}
trap cleanup EXIT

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
    local expected=$1 state deadline=$((SECONDS + 15))
    while (( SECONDS < deadline )); do
        request 200 GET "$meeting/status"
        state=$(jq -er .state "$tmp/body")
        if [[ "$state" == "$expected" ]]; then return; fi
        if [[ "$state" == failed ]]; then break; fi
        sleep 0.1
    done
    echo "$meeting — ожидали $expected, получили $state" >&2
    exit 1
}
