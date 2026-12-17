import { readResult } from './api.js'
import { initialView } from './meetings.js'

const views = document.querySelectorAll('[data-view]')
const result = document.querySelector('#result')
const title = document.querySelector('#result-title')
const hint = document.querySelector('#hint')
const text = document.querySelector('#result-text')
const retry = document.querySelector('#retry-read')
let meeting
let view
let readVersion = 0

export function showResults(next, requested) {
  const changed = next.meeting_id !== meeting?.meeting_id
  const previousState = meeting?.[view].state
  const unlocked = view === 'summary' && next.transcription.state !== meeting?.transcription.state
  const failed = next.summary.state === 'failed' && meeting?.summary.state !== 'failed'
  meeting = next
  for (const tab of views) {
    tab.dataset.state = meeting[tab.dataset.view].state
  }
  const target = changed || requested || failed ? initialView(meeting) : view
  if (changed || target !== view || unlocked || previousState !== next[target].state) openView(target)
}

async function openView(name) {
  view = name
  const version = ++readVersion
  for (const tab of views) tab.setAttribute('aria-pressed', tab.dataset.view === view)
  text.hidden = retry.hidden = title.hidden = true
  text.textContent = ''
  hint.hidden = false
  const { state } = meeting[view]
  const busy = state === 'created' || state === 'processing'
  result.classList.toggle('busy', busy)
  if (state === 'not_started') {
    hint.textContent = name === 'transcription'
      ? 'Запись можно прослушать уже сейчас. После расшифровки вы сможете создать выжимку.'
      : meeting.transcription.state === 'transcribed'
        ? 'Выжимка ещё не создана.'
        : 'Сначала нужна готовая расшифровка.'
    return
  }
  if (state === 'failed') {
    hint.textContent = name === 'summary' ? 'Расшифровка доступна на соседней вкладке.' : 'Загружать запись заново не нужно.'
    return
  }
  if (busy) {
    title.hidden = false
    title.textContent = state === 'created' ? 'Задача в очереди'
      : name === 'summary' ? 'Готовим выжимку' : 'Распознаём речь'
    hint.textContent = 'Текст появится здесь, когда обработка завершится.'
    return
  }
  hint.textContent = 'Загружаем текст…'
  try {
    const body = await readResult(meeting.meeting_id, name)
    if (version !== readVersion) return
    title.textContent = 'Итоги встречи'
    title.hidden = name !== 'summary'
    text.textContent = body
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
