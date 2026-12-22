async function getResponse(path, options) {
  let response
  try {
    response = await fetch(path, { cache: 'no-store', redirect: 'error', ...options })
  } catch {
    const error = new Error('Проверьте соединение с сервером и попробуйте ещё раз.')
    error.retryable = true
    throw error
  }
  if (!response.ok) {
    if (response.status === 413) throw new Error('Размер файла превышает лимит сервера.')
    if (response.status === 409 && path === '/meetings') throw new Error('Ключ уже использован. Выберите файл заново.')
    if (response.status === 404) {
      if (path.endsWith('/original')) throw new Error('Исходная запись недоступна.')
      throw new Error('Встреча не найдена. Проверьте номер в ссылке.')
    }
    const message = await serverMessage(response)
    const error = new Error(message || 'Сервер не смог выполнить запрос. Попробуйте ещё раз.')
    error.retryable = response.status === 503
    throw error
  }
  return response
}

async function serverMessage(response) {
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

async function request(path, options) {
  const response = await getResponse(path, options)
  try {
    return await response.json()
  } catch {
    throw new Error('Не удалось прочитать ответ сервера. Попробуйте ещё раз.')
  }
}

function validOperation(operation, done) {
  return ['not_started', 'created', 'processing', 'failed', done].includes(operation?.state)
}

function validMeeting(meeting) {
  return Number.isSafeInteger(meeting?.meeting_id) && meeting.meeting_id > 0 &&
    typeof meeting.created_at === 'string' && Number.isFinite(Date.parse(meeting.created_at)) &&
    ['uploaded', 'created', 'processing', 'transcribed', 'summarized', 'completed', 'failed'].includes(meeting.state) &&
    validOperation(meeting.transcription, 'transcribed') && validOperation(meeting.summary, 'summarized')
}

export async function listMeetings() {
  const list = await request('/meetings')
  if (!Array.isArray(list) || !list.every(validMeeting)) {
    throw new Error('Не удалось прочитать список встреч. Обновите список.')
  }
  return list
}

export async function getStatus(id) {
  const meeting = await request('/meetings/' + id + '/status')
  if (!validMeeting(meeting) || meeting.meeting_id !== id) {
    throw new Error('Не удалось прочитать статус встречи. Обновите статус.')
  }
  return meeting
}

export async function getWaveform(id, signal) {
  const wave = await request('/meetings/' + id + '/waveform', { signal })
  if (wave?.state === 'pending') return wave
  if (wave?.state !== 'ready' || !Number.isSafeInteger(wave.duration_ms) || wave.duration_ms <= 0) return null
  // 2048 байт пиков занимают до 2732 символов в Base64.
  if (typeof wave.peaks !== 'string' || wave.peaks.length > 2732) return null
  let bytes
  try {
    bytes = atob(wave.peaks)
  } catch {
    return null
  }
  if (!bytes.length || bytes.length > 2048) return null
  return { ...wave, peaks: Uint8Array.from(bytes, byte => byte.charCodeAt(0)) }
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

export function processMeeting(meeting, view) {
  const operation = view === 'transcription' ? 'transcribe' : 'summarize'
  const retry = meeting[view].state === 'failed' ? '/retry' : ''
  return request('/meetings/' + meeting.meeting_id + '/' + operation + retry, { method: 'POST' })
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

export function originalURL(id) {
  return '/meetings/' + id + '/original'
}

export async function readOriginal(id, signal) {
  const response = await getResponse(originalURL(id), { signal })
  try {
    const file = await response.blob()
    // WebKit не распознаёт M4A без явного типа. Остальные форматы браузер определяет сам.
    const type = await file.slice(4, 8).text() === 'ftyp' ? 'audio/mp4' : ''
    return file.slice(0, file.size, type)
  } catch {
    throw new Error('Не удалось загрузить запись. Попробуйте ещё раз.')
  }
}
