import { originalURL, readOriginal } from './api.js'
import { timecode } from './meetings.js'

const audio = document.querySelector('audio')
const button = document.querySelector('#playback')
const seek = document.querySelector('#seek')
const speed = document.querySelector('#speed')
const download = document.querySelector('#download')
const error = document.querySelector('#audio-error')
const duration = document.querySelector('#duration')
const position = document.querySelector('#position')
let meetingID
let loading

function playbackState() {
  button.setAttribute('aria-label', audio.paused ? 'Воспроизвести запись' : 'Пауза')
  button.querySelector('use').setAttribute('href', audio.paused ? '#play' : '#pause')
}

function showPosition(seconds) {
  seek.value = seconds
  seek.style.setProperty('--played', 100 * seek.valueAsNumber / seek.max + '%')
  position.textContent = timecode(seconds)
  const label = seek.disabled ? position.textContent : position.textContent + ' из ' + duration.textContent
  seek.setAttribute('aria-valuetext', label)
}

export function clearAudio() {
  loading?.abort()
  loading = null
  audio.pause()
  if (audio.src) URL.revokeObjectURL(audio.src)
  audio.removeAttribute('src')
  audio.load()
  duration.textContent = '–:––'
  seek.disabled = true
  seek.max = 1
  showPosition(0)
  button.disabled = false
  playbackState()
}

export function setupPlayer(id) {
  clearAudio()
  meetingID = id
  error.hidden = true
  download.href = originalURL(id)
}

function playbackFailed(message) {
  clearAudio()
  error.textContent = message || 'Не удалось воспроизвести запись. Попробуйте снова или скачайте оригинал.'
  error.hidden = false
}

button.onclick = async () => {
  if (!audio.paused) return audio.pause()
  error.hidden = true
  const controller = new AbortController()
  loading = controller
  let file
  if (!audio.src) {
    button.disabled = true
    button.setAttribute('aria-label', 'Загрузка записи')
    duration.textContent = 'Загрузка…'
    try {
      // Сервер не поддерживает Range. Для перемотки загружаем запись целиком.
      file = await readOriginal(meetingID, controller.signal)
    } catch (err) {
      if (!controller.signal.aborted) playbackFailed(err.message)
      return
    }
    if (controller.signal.aborted) return
  }
  try {
    if (file) {
      // slice(0) убирает application/octet-stream, чтобы браузер сам определил формат.
      audio.src = URL.createObjectURL(file.slice(0))
      button.disabled = false
    }
    await audio.play()
  } catch (err) {
    if (controller.signal.aborted || err.name === 'AbortError') return
    if (err.name === 'NotAllowedError') {
      playbackState()
      error.textContent = 'Запись загружена. Нажмите воспроизведение ещё раз.'
      error.hidden = false
    } else {
      playbackFailed()
    }
  }
}
audio.onplay = audio.onpause = playbackState
audio.ondurationchange = () => {
  if (!Number.isFinite(audio.duration) || audio.duration <= 0) return
  seek.disabled = false
  seek.max = audio.duration
  duration.textContent = timecode(audio.duration)
  showPosition(audio.currentTime)
}
audio.ontimeupdate = () => showPosition(audio.currentTime)
seek.oninput = () => {
  audio.currentTime = seek.valueAsNumber
  showPosition(seek.valueAsNumber)
}
speed.onchange = () => {
  audio.defaultPlaybackRate = Number(speed.value)
  audio.playbackRate = audio.defaultPlaybackRate
}
window.addEventListener('pagehide', clearAudio)
