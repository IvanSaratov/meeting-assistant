import './upload.js'
import { setupPlayer, clearAudio } from './player.js'
import { showResults } from './results.js'
import { request, selectedID, statusLabel, isBusy, processMeeting, operationChanged } from './meetings.js'

const $ = selector => document.querySelector(selector)
const mobile = matchMedia('(max-width: 760px)')
const selection = new URLSearchParams(location.search).get('meeting')
const statusPollMs = Number(document.body.dataset.statusPollMs)
const listPollMs = Number(document.body.dataset.listPollMs)
const shortDate = new Intl.DateTimeFormat('ru', { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })
const fullDate = new Intl.DateTimeFormat('ru', { dateStyle: 'long', timeStyle: 'medium' })

function showStatus(node, meeting) {
  node.dataset.state = meeting.state
  node.textContent = statusLabel(meeting)
}

function date(node, value, format) {
  const instant = new Date(value)
  node.dateTime = value
  node.title = fullDate.format(instant)
  node.textContent = format.format(instant)
}

function showList(list, id) {
  $('#count').textContent = list.length
  $('#list').replaceChildren(...list.map(meeting => {
    const row = $('#row').content.firstElementChild.cloneNode(true)
    row.href = '?meeting=' + meeting.meeting_id
    if (meeting.meeting_id === id) row.setAttribute('aria-current', 'page')
    row.querySelector('strong').textContent = 'Встреча №' + meeting.meeting_id
    date(row.querySelector('time'), meeting.created_at, shortDate)
    const preview = row.querySelector('p')
    preview.textContent = meeting.description || meeting.error_message || ''
    preview.hidden = !preview.textContent
    showStatus(row.querySelector('.state'), meeting)
    return row
  }))
}

let current
let timer
let revision = 0
let sending = false
let requestedView

function showMeeting(meeting) {
  if (current?.meeting_id !== meeting.meeting_id) {
    setupPlayer(meeting.meeting_id)
    requestedView = null
    $('#command-error').hidden = true
  }
  // Сервер мог принять команду, даже если ответ на POST потерялся.
  const updated = requestedView && operationChanged(current[requestedView], meeting[requestedView])
  if (updated) $('#command-error').hidden = true
  current = meeting
  $('#status-error').hidden = true
  showCommands()
  $('article').hidden = false
  $('#title').textContent = 'Встреча №' + meeting.meeting_id
  document.title = $('#title').textContent + ' · Конспект'
  showStatus($('#state'), meeting)
  date($('#created'), meeting.created_at, fullDate)
  showResults(meeting, updated ? requestedView : null)
  if (updated) requestedView = null
}

function notice(title, text, empty = false) {
  $('#first-upload').hidden = !empty
  $('#retry-list').hidden = empty
  $('.workspace').hidden = true
  $('#notice').hidden = false
  $('#notice-title').textContent = title
  $('#notice-text').textContent = text
}

async function loadList() {
  if (sending) return
  clearTimeout(timer)
  const version = ++revision
  const refresh = $('#refresh-list')
  refresh.disabled = $('#retry-list').disabled = true
  try {
    const list = await request('/meetings')
    if (version !== revision) return
    if (!Array.isArray(list)) throw new Error('Не удалось прочитать список встреч.')
    const id = current?.meeting_id ?? selectedID(selection, list, mobile.matches)
    if (!list.length && id === null) {
      notice('Встреч пока нет', 'Загрузите первую запись, чтобы получить расшифровку и выжимку встречи.', true)
      return
    }
    const selected = list.find(item => item.meeting_id === id)
    if (id && !selected) throw new Error('Проверьте номер встречи в ссылке.')
    $('#notice').hidden = true
    $('#list-error').hidden = true
    $('.workspace').hidden = false
    $('.workspace').classList.toggle('selected', selection !== null)
    showList(list, id)
    if (selected) {
      const first = !current
      showMeeting(selected)
      if (first) $('#list [aria-current]')?.scrollIntoView({ block: 'nearest' })
    }
    if (selected && isBusy(selected)) timer = setTimeout(checkStatus, statusPollMs)
    else if (list.some(isBusy)) timer = setTimeout(loadList, listPollMs)
  } catch (error) {
    if (version !== revision) return
    if ($('.workspace').hidden) {
      notice('Не удалось открыть встречи', error.message)
      $('#all').hidden = selection === null
    } else {
      $('#list-error').hidden = false
      $('#list-error').textContent = error.message
    }
  } finally {
    $('#loading').hidden = true
    refresh.disabled = sending
    $('#retry-list').disabled = false
  }
}

function showCommands() {
  const transcribe = $('#transcribe')
  const summarize = $('#summarize')
  const done = current.transcription.state === 'transcribed'
  transcribe.hidden = done
  transcribe.disabled = sending || isBusy(current)
  transcribe.textContent = current.transcription.state === 'failed' ? 'Повторить расшифровку' : 'Расшифровать запись'
  summarize.hidden = current.summary.state === 'summarized'
  summarize.disabled = !done || sending || isBusy(current)
  summarize.classList.toggle('secondary', !done)
  summarize.textContent = current.summary.state === 'failed' ? 'Повторить выжимку' : 'Создать выжимку'
  summarize.title = done ? '' : 'Сначала нужна готовая расшифровка'
  $('#commands').hidden = transcribe.hidden && summarize.hidden
}

async function checkStatus() {
  if (!current) return
  clearTimeout(timer)
  const version = ++revision
  try {
    const status = await request('/meetings/' + current.meeting_id + '/status')
    if (version !== revision || status.meeting_id !== current?.meeting_id) return
    showMeeting(status)
    const badge = $('#list [aria-current] .state')
    if (badge) showStatus(badge, status)
    if (isBusy(status)) timer = setTimeout(checkStatus, statusPollMs)
    else loadList()
  } catch (error) {
    if (version !== revision) return
    $('#status-error span').textContent = error.message
    $('#status-error').hidden = false
  }
}

async function run(view, event) {
  if (sending || !current || isBusy(current) || event.detail > 1) return
  const id = current.meeting_id
  requestedView = view
  sending = true
  clearTimeout(timer)
  revision++
  $('#refresh-list').disabled = true
  $('#command-error').hidden = $('#status-error').hidden = true
  showCommands()
  try {
    await processMeeting(current, view)
  } catch (error) {
    $('#command-error').textContent = error.message
    $('#command-error').hidden = false
  } finally {
    sending = false
    $('#refresh-list').disabled = false
  }
  if (current?.meeting_id === id) await checkStatus()
  else loadList()
}

$('#transcribe').onclick = event => run('transcription', event)
$('#summarize').onclick = event => run('summary', event)
$('#check').onclick = checkStatus
$('#refresh-list').onclick = loadList
window.addEventListener('pageshow', event => {
  if (event.persisted) loadList()
})
$('#retry-list').onclick = loadList
mobile.onchange = () => {
  if (selection !== null) return
  if (mobile.matches) {
    clearAudio()
    current = null
    $('article').hidden = true
  }
  loadList()
}
loadList()
