import test from 'node:test'
import assert from 'node:assert/strict'
import { setImmediate } from 'node:timers/promises'
import { getWaveform } from './assets/api.js'
import { bars, watchWaveform } from './assets/waveform.js'

const ready = { state: 'ready', duration_ms: 6502, peaks: 'AP+A' }

test('read peaks for the selected meeting without downloading the audio', async t => {
  const { signal } = new AbortController()
  t.mock.method(globalThis, 'fetch', async (path, options) => {
    assert.equal(path, '/meetings/42/waveform')
    assert.equal(options.signal, signal)
    return Response.json(ready)
  })
  const wave = await getWaveform(42, signal)
  assert.equal(wave.duration_ms, 6502)
  assert.deepEqual(wave.peaks, new Uint8Array([0, 255, 128]))
})

test('an unavailable or malformed waveform leaves the regular seek bar', async t => {
  const request = t.mock.method(globalThis, 'fetch')
  for (const response of [
    { state: 'unavailable' }, { ...ready, duration_ms: 0 }, { ...ready, peaks: '' },
    { ...ready, peaks: 'not-base64' }, { ...ready, peaks: btoa('x'.repeat(2049)) },
  ]) {
    request.mock.mockImplementation(async () => Response.json(response))
    assert.equal(await getWaveform(42), null)
  }
})

test('narrow waveforms retain pauses and include the last partial group', () => {
  assert.deepEqual(bars([255], 300), [255])
  assert.deepEqual(bars([0, 0], 1), [0])
  assert.deepEqual(bars([10, 20, 0, 0, 60, 90, 120], 9), [15, 0, 90])
})

test('poll while pending, recover from a temporary outage, then stop on success', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const responses = [
    Response.json({ state: 'pending' }),
    new Response(null, { status: 503 }),
    Response.json(ready),
  ]
  const request = t.mock.method(globalThis, 'fetch', async () => responses.shift())
  const show = t.mock.fn()
  const stop = watchWaveform(42, 1500, show)
  t.after(stop)
  await setImmediate()
  assert.equal(show.mock.callCount(), 0)
  t.mock.timers.tick(1500)
  await setImmediate()
  t.mock.timers.tick(3000)
  await setImmediate()
  t.mock.timers.tick(10000)
  assert.equal(request.mock.callCount(), 3)
  assert.equal(show.mock.callCount(), 1)
})

test('switching meetings cancels the request and ignores a late response', async t => {
  const { promise, resolve } = Promise.withResolvers()
  const request = t.mock.method(globalThis, 'fetch', () => promise)
  const show = t.mock.fn()
  const stop = watchWaveform(42, 1500, show)
  stop()
  assert.ok(request.mock.calls[0].arguments[1].signal.aborted)
  resolve(Response.json(ready))
  await setImmediate()
  assert.equal(show.mock.callCount(), 0)
})

test('a persistent network failure allows only two retries', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const request = t.mock.method(globalThis, 'fetch', async () => { throw new TypeError() })
  const show = t.mock.fn()
  t.after(watchWaveform(42, 1500, show))
  for (let i = 0; i < 4; i++) {
    await setImmediate()
    t.mock.timers.tick(10000)
  }
  assert.equal(request.mock.callCount(), 3)
  assert.equal(show.mock.callCount(), 0)
})
