import './upload.js'
import { setupPlayer, clearAudio } from './player.js'
import { showResults } from './results.js'
import { request, selectedID, statusLabel } from './meetings.js'

const $ = selector => document.querySelector(selector)
const mobile = matchMedia('(max-width: 760px)')
const selection = new URLSearchParams(location.search).get('meeting')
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

let currentID

function showMeeting(meeting) {
  if (currentID !== meeting.meeting_id) {
    currentID = meeting.meeting_id
    setupPlayer(currentID)
  }
  $('article').hidden = false
  $('#title').textContent = 'Встреча №' + meeting.meeting_id
  document.title = $('#title').textContent + ' · Конспект'
  showStatus($('#state'), meeting)
  date($('#created'), meeting.created_at, fullDate)
  showResults(meeting)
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
  const refresh = $('#refresh-list')
  refresh.disabled = $('#retry-list').disabled = true
  try {
    const list = await request('/meetings')
    if (!Array.isArray(list)) throw new Error('Не удалось прочитать список встреч.')
    const id = selectedID(selection, list, mobile.matches)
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
      showMeeting(selected)
      $('#list [aria-current]')?.scrollIntoView({ block: 'nearest' })
    }
  } catch (error) {
    if ($('.workspace').hidden) {
      notice('Не удалось открыть встречи', error.message)
      $('#all').hidden = selection === null
    } else {
      $('#list-error').hidden = false
      $('#list-error').textContent = error.message
    }
  } finally {
    $('#loading').hidden = true
    refresh.disabled = $('#retry-list').disabled = false
  }
}

$('#refresh-list').onclick = loadList
$('#retry-list').onclick = loadList
mobile.onchange = () => {
  if (selection !== null) return
  if (mobile.matches) {
    clearAudio()
    currentID = null
    $('article').hidden = true
  }
  loadList()
}
loadList()
