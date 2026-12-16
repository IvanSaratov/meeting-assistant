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
  if (meeting.summary?.state === 'processing') return 'Подготовка выжимки'
  return labels[meeting.state] ?? 'Статус неизвестен'
}

export async function request(path, options) {
  let response
  try {
    response = await fetch(path, { cache: 'no-store', redirect: 'error', ...options })
  } catch {
    throw new Error('Проверьте соединение с сервером и попробуйте ещё раз.')
  }
  if (!response.ok) {
    if (response.status === 404) throw new Error('Встреча не найдена. Проверьте номер в ссылке.')
    throw new Error('Сервер не смог выполнить запрос. Попробуйте ещё раз.')
  }
  try {
    return await response.json()
  } catch {
    throw new Error('Не удалось прочитать ответ сервера. Попробуйте ещё раз.')
  }
}
