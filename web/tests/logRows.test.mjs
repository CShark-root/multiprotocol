import test from 'node:test'
import assert from 'node:assert/strict'
import { indexLogHistory } from '../src/lib/logRows.ts'

const mergeLogRows = (live, history) => indexLogHistory(history, false)(live)

const row = { id: 0, ts: '2026-03-01T04:05:06.789123456+03:00', level: 'info', source: 'panel', msg: 'ok' }
const stored = { ...row, id: 10, ts: '2026-03-01T01:05:06.789Z' }

test('history retry includes missed events and coalesces unassigned SSE IDs', () => {
  const live = { ...row, fields: { a: '1', b: '2' } }
  const persisted = { ...stored, fields: { b: '2', a: '1' } }
  const missed = { ...stored, id: 9, msg: 'missed' }
  const latest = { ...row, msg: 'latest' }
  assert.deepEqual(mergeLogRows([latest, live], [persisted, missed]), [latest, persisted, missed])
})

test('repeated events at the same millisecond keep their multiplicity', () => {
  assert.deepEqual(mergeLogRows([row, row], [stored]), [row, stored])
  const history = [stored, { ...stored, id: 9 }]
  assert.deepEqual(mergeLogRows([row, row], history), history)
  const other = { ...row, fields: { src: 'different' } }
  assert.deepEqual(mergeLogRows([other, row], [stored]), [other, stored])
})

test('assigned IDs take precedence over identical content', () => {
  const fresh = { ...stored, id: 11 }
  assert.deepEqual(mergeLogRows([fresh, fresh, stored], [stored]), [fresh, stored])
})

test('outage longer than a page does not pin old rows above the newest page', () => {
  const before = { ...row, ts: '2026-03-01T01:00:00Z' }
  const merge = indexLogHistory([stored], true)
  assert.deepEqual(merge([row, before]), [stored])
  assert.deepEqual(merge([row, before]), [stored])
})
