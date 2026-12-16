import test from 'node:test'
import assert from 'node:assert/strict'
import { selectedID, statusLabel, request } from './assets/meetings.js'

test('selection is addressable and defaults to the latest meeting on desktop', () => {
  const list = [{ meeting_id: 42 }, { meeting_id: 9 }]
  assert.equal(selectedID(null, list, false), 42)
  assert.equal(selectedID(null, list, true), null)
  assert.equal(selectedID('9', list, true), 9)
  assert.equal(selectedID('1', list, false), 1)
  assert.equal(selectedID(null, [], false), null)
  for (const id of ['0', '../other', '1.5', '9223372036854775808']) {
    assert.throws(() => selectedID(id, list, false), /номер встречи/)
  }
})

test('list distinguishes the two processing operations', () => {
  assert.equal(statusLabel({ state: 'processing', transcription: { state: 'processing' } }), 'Распознавание')
  assert.equal(statusLabel({ state: 'processing', summary: { state: 'processing' } }), 'Подготовка выжимки')
  assert.equal(statusLabel({ state: 'completed' }), 'Готово')
})

test('server and network errors never appear as empty lists or raw responses', async t => {
  t.mock.method(globalThis, 'fetch', async () => new Response('private', { status: 500 }))
  await assert.rejects(request('/meetings'), /Сервер/)
  fetch.mock.mockImplementation(async () => { throw new TypeError('private') })
  await assert.rejects(request('/meetings'), /соединение/)
})

test('upload keeps the original bytes and key when retrying a lost response', async t => {
  const { delivery } = await import('./assets/meetings.js')
  const file = new File(['a'], 'x')
  const upload = delivery(file)
  const keys = []
  t.mock.method(globalThis, 'fetch', async (path, options) => {
    assert.equal(path, '/meetings')
    assert.equal(options.method, 'POST')
    assert.equal(options.body, file)
    keys.push(options.headers['Idempotency-Key'])
    if (keys.length === 1) throw new TypeError()
    return Response.json({ meeting_id: 42 })
  })
  await assert.rejects(upload(), /соединение/)
  assert.equal(await upload(), 42)
  await delivery(file)()
  assert.ok(keys[0])
  assert.equal(keys[0], keys[1])
  assert.notEqual(keys[0], keys[2])
})

test('upload explains local errors and server rejections', async t => {
  const { delivery } = await import('./assets/meetings.js')
  assert.throws(() => delivery(new File([], 'x')), /пуст/)
  const upload = delivery(new File(['a'], 'x'))
  t.mock.method(globalThis, 'fetch', async () => new Response('private', { status: 413 }))
  await assert.rejects(upload(), /размер/i)
  fetch.mock.mockImplementation(async () => Response.json({}))
  await assert.rejects(upload(), /номер встречи/)
})

test('open the summary when ready and format the audio timeline', async () => {
  const { initialView, timecode } = await import('./assets/meetings.js')
  assert.equal(initialView({ summary: { state: 'not_started' } }), 'transcription')
  for (const state of ['summarized', 'processing', 'failed']) {
    assert.equal(initialView({ summary: { state } }), 'summary')
  }
  assert.equal(timecode(0), '0:00')
  assert.equal(timecode(7355.9), '2:02:35')
})

test('results retain every character and reject an HTML response', async t => {
  const { readResult } = await import('./assets/meetings.js')
  const long = 'абв'.repeat(80000) + '\n<конец>\t '
  t.mock.method(globalThis, 'fetch', async path => {
    if (path === '/meetings/42/transcript') return new Response(long)
    if (path === '/meetings/42/summary') return new Response('итог')
    return new Response('private', { headers: { 'Content-Type': 'text/html' } })
  })
  assert.equal(await readResult(42, 'transcription'), long)
  assert.equal(await readResult(42, 'summary'), 'итог')
  await assert.rejects(readResult(41, 'summary'), /ответ/)
})
