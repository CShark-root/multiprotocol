import test from 'node:test'
import assert from 'node:assert/strict'
import { batchNames, initialNaming, nameIssue, subscriptionCSV } from '../src/lib/batch.ts'

test('numbered batches have a hard cap and keep leading zeros', () => {
  const values = { ...initialNaming, prefix: 'guest-', start: '009', count: '200' }
  const names = batchNames(values)
  assert.equal(names.length, 200)
  assert.equal(names[0], 'guest-009')
  assert.equal(names.at(-1), 'guest-208')
  assert.deepEqual(batchNames({ ...values, count: '201' }), [])
  assert.equal(nameIssue(names, ['GUEST-208']).error, 'taken')
})

test('custom lists strip blank lines and detect duplicates before submission', () => {
  const names = batchNames({ ...initialNaming, mode: 'list', list: ' имя\r\n\nExample\n example ' })
  assert.deepEqual(names, ['имя','Example','example'])
  assert.equal(nameIssue(names, []).error, 'duplicate')
  assert.equal(nameIssue(['a b'], []).error, 'invalid')
})

test('CSV escapes formula prefixes and quotes', () => {
  const csv = subscriptionCSV([{id: 42, name: '-12', subscriptionUrl: 'https://example.org/a"b'}])
  assert.ok(csv.includes(`42,"'-12","https://example.org/a""b"`))
})
