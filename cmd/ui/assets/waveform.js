import { getWaveform } from './api.js'

// Волна может готовиться, даже если пользователь не запускал расшифровку.
export function watchWaveform(id, interval, ready) {
  const controller = new AbortController()
  let timer
  let failures = 0

  async function poll() {
    let wave
    try {
      wave = await getWaveform(id, controller.signal)
      if (!wave) return
      failures = 0
    } catch (error) {
      if (!error.retryable || ++failures > 2) return
    }
    if (controller.signal.aborted) return
    if (wave?.state === 'ready') return ready(wave)
    timer = setTimeout(poll, interval)
    interval = Math.min(interval * 2, 10000)
  }

  poll()
  return () => {
    controller.abort()
    clearTimeout(timer)
  }
}

export function bars(peaks, width) {
  const count = Math.min(peaks.length, Math.max(1, Math.floor(width / 3)))
  const values = []
  let start = 0
  for (let i = 1; i <= count; i++) {
    const end = Math.floor(i * peaks.length / count)
    let sum = 0
    for (let j = start; j < end; j++) sum += peaks[j]
    values.push(sum / (end - start))
    start = end
  }
  return values
}
