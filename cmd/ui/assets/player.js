import { serverMessage, timecode } from './meetings.js'

const audio = document.querySelector('audio')
const button = document.querySelector('#playback')
const seek = document.querySelector('#seek')
const download = document.querySelector('#download')
const error = document.querySelector('#audio-error')
const duration = document.querySelector('#duration')
const position = document.querySelector('#position')
let loading

function playbackState() {
  button.setAttribute('aria-label', audio.paused ? 'Воспроизвести запись' : 'Пауза')
  button.querySelector('use').setAttribute('href', audio.paused ? '#play' : '#pause')
}

export function clearAudio() {
  loading?.abort()
  loading = null
  audio.pause()
  if (audio.src) URL.revokeObjectURL(audio.src)
  audio.removeAttribute('src')
  audio.load()
  position.textContent = '0:00'
  duration.textContent = '–:––'
  seek.value = 0
  seek.disabled = true
  button.disabled = false
  playbackState()
}

export function setupPlayer(id) {
  clearAudio()
  error.hidden = true
  download.href = '/meetings/' + id + '/original'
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
  try {
    if (!audio.src) {
      button.disabled = true
      button.setAttribute('aria-label', 'Загрузка записи')
      duration.textContent = 'Загрузка…'
      const response = await fetch(download.href, { signal: controller.signal, redirect: 'error' })
      if (!response.ok) {
        const message = await serverMessage(response)
        if (!controller.signal.aborted) playbackFailed(message)
        return
      }
      // Сервер не поддерживает Range. Для перемотки загружаем запись целиком.
      const file = await response.blob()
      if (controller.signal.aborted) return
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
  if (!Number.isFinite(audio.duration)) return
  seek.disabled = false
  seek.max = audio.duration
  duration.textContent = timecode(audio.duration)
}
audio.ontimeupdate = () => {
  seek.value = audio.currentTime
  position.textContent = timecode(audio.currentTime)
}
seek.oninput = () => { audio.currentTime = seek.valueAsNumber }
window.addEventListener('pagehide', clearAudio)
