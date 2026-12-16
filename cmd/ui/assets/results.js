import { initialView, readResult, statusLabel } from './meetings.js'

const views = document.querySelectorAll('[data-view]')
const hint = document.querySelector('#hint')
const text = document.querySelector('#result-text')
const retry = document.querySelector('#retry-read')
const failure = document.querySelector('#failure')
let meeting
let view
let readVersion = 0

function label(name, state) {
  if (state === 'processing') return name === 'summary' ? 'Подготовка' : 'Распознавание'
  if (state === 'transcribed') return 'Готово'
  return statusLabel({ state })
}

export function showResults(next) {
  const changed = next.meeting_id !== meeting?.meeting_id
  const previousState = meeting?.[view].state
  const unlocked = view === 'summary' && next.transcription.state !== meeting?.transcription.state
  if (changed) view = initialView(next)
  meeting = next
  for (const tab of views) {
    const name = tab.dataset.view
    tab.querySelector('small').textContent = label(name, meeting[name].state)
    tab.dataset.state = meeting[name].state
  }
  failure.textContent = meeting.error_message || meeting.transcription.error_message || meeting.summary.error_message || ''
  failure.hidden = !failure.textContent
  if (changed || unlocked || previousState !== meeting[view].state) openView(view)
}

async function openView(name) {
  view = name
  const version = ++readVersion
  for (const tab of views) tab.setAttribute('aria-pressed', tab.dataset.view === view)
  text.hidden = retry.hidden = true
  text.textContent = ''
  hint.hidden = false
  const { state } = meeting[view]
  if (state === 'not_started') {
    hint.textContent = name === 'transcription'
      ? 'Расшифровка ещё не запущена.'
      : meeting.transcription.state === 'transcribed'
        ? 'Выжимка ещё не создана.'
        : 'Сначала нужна готовая расшифровка.'
    return
  }
  if (state === 'failed') {
    hint.textContent = 'Не удалось завершить обработку.'
    return
  }
  if (state === 'created' || state === 'processing') {
    hint.textContent = state === 'created' ? 'Задача в очереди.' : 'Обработка записи…'
    return
  }
  hint.textContent = 'Загружаем текст…'
  try {
    const result = await readResult(meeting.meeting_id, name)
    if (version !== readVersion) return
    text.textContent = result
    text.hidden = false
    hint.hidden = true
  } catch (error) {
    if (version !== readVersion) return
    hint.textContent = error.message
    retry.hidden = false
  }
}

for (const tab of views) {
  tab.onclick = () => {
    if (view !== tab.dataset.view) openView(tab.dataset.view)
  }
}
retry.onclick = () => openView(view)
