import { originalURL, readOriginal } from './api.js'
import { timecode } from './meetings.js'
import { bars, watchWaveform } from './waveform.js'

const audio = document.querySelector('audio')
const button = document.querySelector('#playback')
const seek = document.querySelector('#seek')
const timeline = document.querySelector('#timeline')
const waveform = document.querySelector('#waveform')
const peaks = document.querySelector('#peaks')
const speed = document.querySelector('#speed')
const download = document.querySelector('#download')
const error = document.querySelector('#audio-error')
const duration = document.querySelector('#duration')
const position = document.querySelector('#position')
let meetingID
let loading
let wave
let stopWaveform

function drawWaveform() {
  if (!wave) return
  const { clientWidth: width, clientHeight: height } = waveform
  const values = bars(wave.peaks, width)
  const path = values.map((value, i) => {
    const x = Math.round((i + 0.5) * width / values.length)
    const size = Math.max(1, Math.round(value / 255 * (height - 4)))
    return `M${x} ${(height - size) / 2}v${size}`
  })
  peaks.setAttribute('d', path.join(''))
}

new ResizeObserver(drawWaveform).observe(timeline)

function playbackState() {
  button.setAttribute('aria-label', audio.paused ? 'Воспроизвести запись' : 'Пауза')
  button.querySelector('use').setAttribute('href', audio.paused ? '#play' : '#pause')
}

function showPosition(seconds) {
  seek.value = seconds
  timeline.style.setProperty('--played', 100 * seek.valueAsNumber / seek.max + '%')
  position.textContent = timecode(seconds)
  const label = seek.disabled ? position.textContent : position.textContent + ' из ' + duration.textContent
  seek.setAttribute('aria-valuetext', label)
}

function resetPlayback() {
  loading?.abort()
  loading = null
  audio.pause()
  if (audio.src) URL.revokeObjectURL(audio.src)
  audio.removeAttribute('src')
  audio.load()
  duration.textContent = wave ? timecode(wave.duration_ms / 1000) : '–:––'
  seek.disabled = true
  seek.max = 1
  showPosition(0)
  button.disabled = false
  playbackState()
}

export function clearAudio() {
  stopWaveform?.()
  wave = null
  peaks.removeAttribute('d')
  resetPlayback()
}

export function setupPlayer(id) {
  clearAudio()
  meetingID = id
  error.hidden = true
  download.href = originalURL(id)
  stopWaveform = watchWaveform(id, Number(document.body.dataset.statusPollMs), data => {
    wave = data
    if (seek.disabled && !button.disabled) duration.textContent = timecode(wave.duration_ms / 1000)
    drawWaveform()
  })
}

function playbackFailed(message) {
  resetPlayback()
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
      audio.src = URL.createObjectURL(file)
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
