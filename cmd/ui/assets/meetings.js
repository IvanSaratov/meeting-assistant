export function selectedID(value, list, mobile) {
  if (value === null) return mobile ? null : list[0]?.meeting_id ?? null
  if (!/^[1-9]\d*$/.test(value) || !Number.isSafeInteger(Number(value))) {
    throw new Error('Проверьте номер встречи в ссылке.')
  }
  return Number(value)
}

const labels = {
  not_started: 'Не запущено',
  uploaded: 'Загружено',
  created: 'В очереди',
  processing: 'Распознавание',
  transcribed: 'Расшифровано',
  summarized: 'Готово',
  completed: 'Готово',
  failed: 'Ошибка',
}

export function statusLabel(meeting) {
  const label = meeting.summary?.state === 'processing'
    ? 'Подготовка выжимки'
    : labels[meeting.state] ?? 'Статус неизвестен'
  if (!['created', 'processing'].includes(meeting.state)) return label
  const task = [meeting.transcription, meeting.summary].find(op => op?.state === meeting.state)
  return task?.task_id ? label + ' · Задача №' + task.task_id : label
}

async function getResponse(path, options) {
  let response
  try {
    response = await fetch(path, { cache: 'no-store', redirect: 'error', ...options })
  } catch {
    throw new Error('Проверьте соединение с сервером и попробуйте ещё раз.')
  }
  if (!response.ok) {
    if (response.status === 413) throw new Error('Размер файла превышает лимит сервера.')
    if (response.status === 409 && path === '/meetings') throw new Error('Ключ уже использован. Выберите файл заново.')
    if (response.status === 404) throw new Error('Встреча не найдена. Проверьте номер в ссылке.')
    const message = await serverMessage(response)
    throw new Error(message || 'Сервер не смог выполнить запрос. Попробуйте ещё раз.')
  }
  return response
}

export async function serverMessage(response) {
  const failure = await response.json().catch(() => null)
  return {
    database_unavailable: 'База данных временно недоступна. Повторите позже.',
    result_not_ready: 'Результат ещё не готов.',
    file_unavailable: 'Файл встречи недоступен.',
    task_failed: 'Операция завершилась ошибкой. Повторите её.',
    task_not_started: 'Сначала запустите обработку.',
    transcription_not_ready: 'Сначала дождитесь расшифровки.',
    provider_disabled: 'Обработчик этой операции отключён на сервере.',
  }[failure?.error]
}

export async function request(path, options) {
  const response = await getResponse(path, options)
  try {
    return await response.json()
  } catch {
    throw new Error('Не удалось прочитать ответ сервера. Попробуйте ещё раз.')
  }
}

// Создаём ключ при выборе файла, чтобы при повторной отправке он остался прежним.
export function delivery(file) {
  if (!file.size) throw new Error('Файл пуст. Выберите другую запись.')
  const key = Array.from(crypto.getRandomValues(new Uint8Array(16)),
    byte => byte.toString(16).padStart(2, '0')).join('')
  return async signal => {
    const result = await request('/meetings', {
      method: 'POST', body: file, signal, headers: { 'Idempotency-Key': key },
    })
    if (!Number.isSafeInteger(result?.meeting_id) || result.meeting_id <= 0) {
      throw new Error('Сервер не вернул номер встречи. Повторите отправку.')
    }
    return result.meeting_id
  }
}

export function initialView(meeting) {
  return meeting.summary.state === 'not_started' ? 'transcription' : 'summary'
}

export async function readResult(id, view) {
  const resource = view === 'summary' ? 'summary' : 'transcript'
  const response = await getResponse('/meetings/' + id + '/' + resource)
  try {
    if (response.headers.get('Content-Type')?.split(';')[0] === 'text/plain') {
      const text = await response.text()
      if (text) return text
    }
  } catch {
    throw new Error('Не удалось прочитать весь текст. Загрузите его ещё раз.')
  }
  throw new Error('Сервер вернул неожиданный ответ.')
}

export function timecode(seconds) {
  const pad = n => String(n).padStart(2, '0')
  const hours = Math.floor(seconds / 3600)
  const minutes = Math.floor(seconds / 60) % 60
  return (hours ? hours + ':' + pad(minutes) : minutes) + ':' + pad(Math.floor(seconds % 60))
}

export function isBusy(meeting) {
  return [meeting.transcription, meeting.summary].some(op => ['created', 'processing'].includes(op.state))
}

export function processMeeting(meeting, view) {
  const operation = view === 'transcription' ? 'transcribe' : 'summarize'
  const retry = meeting[view].state === 'failed' ? '/retry' : ''
  return request('/meetings/' + meeting.meeting_id + '/' + operation + retry, { method: 'POST' })
}

export function operationChanged(before, after) {
  return before.state !== after.state || before.state_changed_at !== after.state_changed_at
}
