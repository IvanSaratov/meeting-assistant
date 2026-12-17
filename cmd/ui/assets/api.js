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
    if (response.status === 404) {
      if (path.endsWith('/original')) throw new Error('Исходная запись недоступна.')
      throw new Error('Встреча не найдена. Проверьте номер в ссылке.')
    }
    const message = await serverMessage(response)
    throw new Error(message || 'Сервер не смог выполнить запрос. Попробуйте ещё раз.')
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

export async function listMeetings() {
  const list = await request('/meetings')
  if (!Array.isArray(list)) throw new Error('Не удалось прочитать список встреч.')
  return list
}

export function getStatus(id) {
  return request('/meetings/' + id + '/status')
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
    return await response.blob()
  } catch {
    throw new Error('Не удалось загрузить запись. Попробуйте ещё раз.')
  }
}
