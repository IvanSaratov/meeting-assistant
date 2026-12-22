import test from 'node:test'
import assert from 'node:assert/strict'
import { delivery, getStatus, listMeetings, processMeeting, readOriginal, readResult } from './assets/api.js'
import { initialView, isBusy, listUpdate, operationChanged, selectedID, statusLabel, timecode } from './assets/meetings.js'

const uploaded = {
  meeting_id: 42, created_at: '2026-01-01T10:00:00Z', state: 'uploaded',
  transcription: { state: 'not_started' }, summary: { state: 'not_started' },
}

function safeMessage(err) {
  return err?.constructor === Error && err.message.trim() !== '' && !err.message.includes('private')
}

test('selection is addressable and defaults to the latest meeting on desktop', () => {
  const list = [{ meeting_id: 42 }, { meeting_id: 9 }]
  assert.equal(selectedID(null, list, false), 42)
  assert.equal(selectedID(null, list, true), null)
  assert.equal(selectedID('9', list, true), 9)
  assert.equal(selectedID('1', list, false), 1)
  assert.equal(selectedID(null, [], false), null)
  for (const id of ['0', '../other', '1.5', '9223372036854775808']) {
    assert.throws(() => selectedID(id, list, false), safeMessage)
  }
})

test('list distinguishes the two processing operations', () => {
  assert.equal(statusLabel({ state: 'processing', transcription: { state: 'processing' } }), 'Распознавание')
  assert.equal(statusLabel({ state: 'processing', summary: { state: 'processing' } }), 'Подготовка выжимки')
  assert.equal(statusLabel({ state: 'completed' }), 'Готово')
  assert.equal(statusLabel({ state: 'created', transcription: { state: 'created', task_id: 12 } }), 'В очереди · Задача №12')
  assert.equal(statusLabel({
    state: 'processing',
    transcription: { state: 'transcribed', task_id: 12 },
    summary: { state: 'processing', task_id: 39 },
  }), 'Подготовка выжимки · Задача №39')
})

test('server and network errors never appear as empty lists or raw responses', async t => {
  t.mock.method(globalThis, 'fetch', async () => new Response('private', { status: 500 }))
  await assert.rejects(listMeetings(), err => safeMessage(err) && !err.retryable)
  fetch.mock.mockImplementation(async () => Response.json({}))
  await assert.rejects(listMeetings(), safeMessage)
  fetch.mock.mockImplementation(async () => { throw new TypeError('private') })
  await assert.rejects(listMeetings(), err => safeMessage(err) && err.retryable)
})

test('reject the entire list if a meeting cannot be displayed', async t => {
  const request = t.mock.method(globalThis, 'fetch')
  for (const item of [
    null, { ...uploaded, meeting_id: 0 }, { ...uploaded, created_at: 'private' },
    { ...uploaded, state: '' }, { ...uploaded, transcription: null }, { ...uploaded, summary: {} },
  ]) {
    request.mock.mockImplementation(async () => Response.json([uploaded, item]))
    await assert.rejects(listMeetings(), safeMessage)
  }
  request.mock.mockImplementation(async () => Response.json([uploaded]))
  assert.deepEqual(await listMeetings(), [uploaded])
})

test('reject an incomplete status or a status for another meeting', async t => {
  const request = t.mock.method(globalThis, 'fetch')
  for (const status of [
    { ...uploaded, meeting_id: 43 }, { ...uploaded, created_at: null },
    { ...uploaded, summary: { state: 'private' } },
  ]) {
    request.mock.mockImplementation(async () => Response.json(status))
    await assert.rejects(getStatus(42), safeMessage)
  }
})

test('give WebKit the media type for M4A without changing the original bytes', async t => {
  const audio = new Blob(['\0\0\0 ftypM4A '], { type: 'application/octet-stream' })
  t.mock.method(globalThis, 'fetch', async () => new Response(audio))
  const file = await readOriginal(42)
  assert.equal(file.type, 'audio/mp4')
  assert.deepEqual(await file.arrayBuffer(), await audio.arrayBuffer())
})

test('status and original belong to the selected meeting and audio loading is cancellable', async t => {
  const { signal } = new AbortController()
  const audio = new Uint8Array([0, 128, 255])
  t.mock.method(globalThis, 'fetch', async (path, options) => {
    if (path === '/meetings/42/status') return Response.json(uploaded)
    assert.equal(path, '/meetings/42/original')
    assert.equal(options.signal, signal)
    return new Response(audio)
  })
  assert.equal((await getStatus(42)).meeting_id, 42)
  const recording = await readOriginal(42, signal)
  assert.deepEqual(new Uint8Array(await recording.arrayBuffer()), audio)
  fetch.mock.mockImplementation(async () => new Response('private', { status: 404 }))
  await assert.rejects(readOriginal(42, signal), err => safeMessage(err) && /запись/i.test(err.message))
})

test('upload keeps the original bytes and key after a lost response and a database outage', async t => {
  const file = new File(['a'], 'x')
  const upload = delivery(file)
  const keys = []
  t.mock.method(globalThis, 'fetch', async (path, options) => {
    assert.equal(path, '/meetings')
    assert.equal(options.method, 'POST')
    assert.equal(options.body, file)
    keys.push(options.headers['Idempotency-Key'])
    if (keys.length === 1) throw new TypeError()
    if (keys.length === 2) return Response.json({ error: 'database_unavailable', detail: 'private' }, { status: 503 })
    return Response.json({ meeting_id: 42 })
  })
  await assert.rejects(upload(), { retryable: true })
  await assert.rejects(upload(), err => safeMessage(err) && err.retryable && /база данных/i.test(err.message))
  assert.equal(await upload(), 42)
  await delivery(file)()
  assert.ok(keys[0])
  assert.equal(keys[0], keys[1])
  assert.equal(keys[0], keys[2])
  assert.notEqual(keys[0], keys[3])
})

test('upload explains local errors and server rejections', async t => {
  assert.throws(() => delivery(new File([], 'x')), /пуст/)
  const upload = delivery(new File(['a'], 'x'))
  t.mock.method(globalThis, 'fetch', async () => new Response('private', { status: 413 }))
  await assert.rejects(upload(), err => safeMessage(err) && /размер/i.test(err.message))
  fetch.mock.mockImplementation(async () => Response.json({}))
  await assert.rejects(upload(), safeMessage)
})

test('keep a completed transcript available after a summary failure', () => {
  const meeting = { transcription: { state: 'transcribed' }, summary: { state: 'failed' }, state: 'failed' }
  assert.equal(initialView(meeting), 'transcription')
  assert.equal(statusLabel(meeting), 'Ошибка выжимки')
})

test('open the summary when started', () => {
  assert.equal(initialView({ summary: { state: 'not_started' } }), 'transcription')
  for (const state of ['summarized', 'processing', 'failed']) {
    assert.equal(initialView({ summary: { state } }), 'summary')
  }
})

test('format the audio timeline', () => {
  assert.equal(timecode(0), '0:00')
  assert.equal(timecode(7355.9), '2:02:35')
})

test('results retain every character and reject an HTML response', async t => {
  const long = 'абв'.repeat(80000) + '\n<конец>\t '
  t.mock.method(globalThis, 'fetch', async path => {
    if (path === '/meetings/42/transcript') return new Response(long)
    if (path === '/meetings/42/summary') return new Response('итог')
    return new Response('private', { headers: { 'Content-Type': 'text/html' } })
  })
  assert.equal(await readResult(42, 'transcription'), long)
  assert.equal(await readResult(42, 'summary'), 'итог')
  await assert.rejects(readResult(41, 'summary'), safeMessage)
})

test('a queued or running operation keeps the meeting busy', () => {
  const idle = { state: 'not_started' }
  assert.equal(isBusy({ transcription: idle, summary: idle }), false)
  for (const state of ['created', 'processing']) {
    assert.ok(isBusy({ transcription: { state }, summary: idle }))
    assert.ok(isBusy({ transcription: { state: 'transcribed' }, summary: { state } }))
  }
})

test('the list keeps updating while another meeting is busy', () => {
  const active = { ...uploaded, state: 'processing', transcription: { state: 'processing' } }
  const other = { ...uploaded, meeting_id: 9, state: 'created', transcription: { state: 'created' } }
  assert.deepEqual(listUpdate([active, other], 42, false), { meeting: active, pollList: true })
  assert.deepEqual(listUpdate([active, other], 42, true), { meeting: null, pollList: true })
  assert.equal(listUpdate([active, { ...uploaded, meeting_id: 9 }], 42, false).pollList, false)
  assert.equal(listUpdate([uploaded, other], 42, false).pollList, true)
  assert.equal(listUpdate([active], null, false).pollList, true)
})

test('processing chooses the explicit start and retry APIs', async t => {
  const meeting = { meeting_id: 19, transcription: { state: 'not_started' }, summary: { state: 'not_started' } }
  const paths = []
  t.mock.method(globalThis, 'fetch', async (path, options) => {
    paths.push(options.method + ' ' + path)
    return Response.json({ task_id: 23 }, { status: 202 })
  })
  await processMeeting(meeting, 'transcription')
  meeting.transcription.state = 'failed'
  await processMeeting(meeting, 'transcription')
  meeting.transcription.state = 'transcribed'
  await processMeeting(meeting, 'summary')
  meeting.summary.state = 'failed'
  await processMeeting(meeting, 'summary')
  assert.deepEqual(paths, [
    'POST /meetings/19/transcribe', 'POST /meetings/19/transcribe/retry',
    'POST /meetings/19/summarize', 'POST /meetings/19/summarize/retry',
  ])
})

test('a disabled provider is explained without echoing response details', async t => {
  t.mock.method(globalThis, 'fetch', async () => Response.json({ error: 'provider_disabled', detail: 'private' }, { status: 503 }))
  const meeting = { meeting_id: 9, transcription: { state: 'not_started' } }
  await assert.rejects(processMeeting(meeting, 'transcription'), err => safeMessage(err) && err.message.includes('отключ'))
})

test('a changed operation confirms a command even after a lost POST response', () => {
  const before = { state: 'failed', state_changed_at: '2026-12-12T10:30:00Z' }
  assert.equal(operationChanged(before, { ...before }), false)
  assert.equal(operationChanged(before, { ...before, state: 'created' }), true)
  assert.equal(operationChanged(before, { ...before, state: 'summarized' }), true)
  assert.equal(operationChanged(before, { ...before, state_changed_at: '2026-12-12T10:31:00Z' }), true)
})
