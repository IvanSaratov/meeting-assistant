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
  if (meeting.state === 'failed') {
    if (meeting.summary?.state === 'failed') return 'Ошибка выжимки'
    if (meeting.transcription?.state === 'failed') return 'Ошибка расшифровки'
  }
  const label = meeting.summary?.state === 'processing'
    ? 'Подготовка выжимки'
    : labels[meeting.state] ?? 'Статус неизвестен'
  if (!['created', 'processing'].includes(meeting.state)) return label
  const task = [meeting.transcription, meeting.summary].find(op => op?.state === meeting.state)
  return task?.task_id ? label + ' · Задача №' + task.task_id : label
}

export function initialView(meeting) {
  if (meeting.summary.state === 'failed' && meeting.transcription?.state === 'transcribed') return 'transcription'
  return meeting.summary.state === 'not_started' ? 'transcription' : 'summary'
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

export function listUpdate(list, id, keepStatus) {
  const selected = list.find(item => item.meeting_id === id)
  if (id && !selected) throw new Error('Проверьте номер встречи в ссылке.')
  return {
    meeting: keepStatus ? null : selected,
    pollList: list.some(item => item !== selected && isBusy(item)),
  }
}

export function operationChanged(before, after) {
  return before.state !== after.state || before.state_changed_at !== after.state_changed_at
}
