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
