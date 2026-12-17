import './upload.js'
import { setupPlayer, clearAudio } from './player.js'
import { showResults } from './results.js'
import { listMeetings, getStatus, processMeeting } from './api.js'
import { selectedID, statusLabel, isBusy, operationChanged } from './meetings.js'

const $ = selector => document.querySelector(selector)
const mobile = matchMedia('(max-width: 760px)')
const selection = new URLSearchParams(location.search).get('meeting')
const statusPollMs = Number(document.body.dataset.statusPollMs)
const listPollMs = Number(document.body.dataset.listPollMs)
const shortDate = new Intl.DateTimeFormat('ru', { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })
const fullDate = new Intl.DateTimeFormat('ru', { dateStyle: 'long' })
const clock = new Intl.DateTimeFormat('ru', { timeStyle: 'short' })

let current
let timer
let revision = 0
let sending = false
let requestedView

function setupTheme() {
  const system = matchMedia('(prefers-color-scheme: dark)')
  const button = $('#theme')
  let preference
  try {
    preference = localStorage.getItem('theme')
  } catch {
    // Браузер может запретить доступ к хранилищу.
  }

  function apply() {
    const dark = preference ? preference === 'dark' : system.matches
    document.documentElement.dataset.theme = dark ? 'dark' : 'light'
    button.title = dark ? 'Включить светлую тему' : 'Включить тёмную тему'
    button.setAttribute('aria-label', button.title)
    button.querySelector('use').setAttribute('href', dark ? '#sun' : '#moon')
  }

  system.onchange = apply
  button.onclick = () => {
    preference = document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark'
    apply()
    try {
      localStorage.setItem('theme', preference)
    } catch {
      // Выбранная тема останется на текущей странице.
    }
  }
  apply()
}

function showStatus(node, meeting) {
  node.dataset.state = meeting.state
  node.textContent = statusLabel(meeting)
}

function date(node, value, format) {
  const instant = new Date(value)
  node.dateTime = value
  node.title = instant.toLocaleString('ru')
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
  document.title = $('#title').textContent + ' · Meeting Assistans'
  showStatus($('#state'), meeting)
  date($('#created'), meeting.created_at, fullDate)
  date($('#created-time'), meeting.created_at, clock)
  showResults(meeting, updated)
  if (updated) requestedView = null
}

function showCommands() {
  const transcribe = $('#transcribe')
  const summarize = $('#summarize')
  const done = current.transcription.state === 'transcribed'
  const operation = done ? current.summary : current.transcription
  const failed = operation.state === 'failed'
  $('#commands').hidden = isBusy(current) || current.summary.state === 'summarized'
  transcribe.hidden = done
  summarize.hidden = !done
  transcribe.disabled = summarize.disabled = sending
  transcribe.textContent = failed ? 'Повторить расшифровку' : 'Расшифровать запись'
  summarize.textContent = failed ? 'Повторить выжимку' : 'Создать выжимку'
  $('#failure').hidden = !failed
  if (failed) {
    $('#failure strong').textContent = done ? 'Не удалось создать выжимку' : 'Не удалось расшифровать запись'
    $('#failure p').textContent = operation.error_message || current.error_message || ''
  }
}

function showNotice(title, text, empty = false) {
  $('#drop-hint').hidden = !empty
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
    const list = await listMeetings()
    if (version !== revision) return
    const id = current?.meeting_id ?? selectedID(selection, list, mobile.matches)
    if (!list.length && id === null) {
      showNotice('Встреч пока нет', 'Загрузите первую запись, чтобы получить расшифровку и выжимку встречи.', true)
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
      showNotice('Не удалось открыть встречи', error.message)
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

async function checkStatus() {
  if (!current || sending) return
  clearTimeout(timer)
  const version = ++revision
  try {
    const status = await getStatus(current.meeting_id)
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

setupTheme()
$('#transcribe').onclick = event => run('transcription', event)
$('#summarize').onclick = event => run('summary', event)
$('#check').onclick = checkStatus
$('#refresh-list').onclick = loadList
window.addEventListener('pageshow', event => {
  if (!event.persisted) return
  if (current) setupPlayer(current.meeting_id)
  loadList()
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
