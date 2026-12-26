import test from 'node:test'
import assert from 'node:assert/strict'
import { canSelect, completeDay, minuteRefresh, minuteTicks, wallClock, zoneLabel } from '../src/lib/minuteChart.ts'

test('server minute window takes priority over calendar age with fallback for older panels', () => {
  const day = '2026-03-22'
  const today = { day: '2026-03-30', bytes: 0 }
  assert.equal(canSelect(day, [{ day, inMinuteWindow: true }, today]), true)
  assert.equal(canSelect(day, [{ day, inMinuteWindow: false }, today]), false)
  assert.equal(canSelect('2026-10-19', [{ day: '2026-10-19', inMinuteWindow: false }, { day: '2026-10-26' }]), false)
  assert.equal(canSelect(day, [today]), false)
  assert.equal(canSelect('2026-03-23', [today]), true)
  assert.equal(canSelect(day), false)
})

const row = (date, offset) => ({ minute: Date.parse(date) / 1000, offset, up: 0, down: 0 })

test('calendar labels use the offset of each server sample', () => {
  const first = row('2026-10-24T22:00Z', 120)
  const last = row('2026-10-25T22:59Z', 60)
  assert.equal(wallClock(first).toISOString(), '2026-10-25T00:00:00.000Z')
  assert.equal(wallClock(last).toISOString(), '2026-10-25T23:59:00.000Z')
  assert.equal(zoneLabel(-210), 'UTC−03:30')
  assert.equal(zoneLabel(345), 'UTC+05:45')
  assert.equal(zoneLabel(0), 'UTC+00:00')
  assert.equal(completeDay([first, last], '2026-10-25'), true)
  assert.equal(completeDay([first, row('2026-10-25T17:59Z', 60)], '2026-10-25'), false)
  assert.equal(completeDay([row('2026-10-25T15:00Z', 60), last], '2026-10-25'), false)
  assert.equal(completeDay([], '2026-10-25'), false)
})

test('poll moving edges, not historical days within the retention window', () => {
  const current = '2026-12-24'
  assert.equal(minuteRefresh(null, current), 60000)
  assert.equal(minuteRefresh(current, current), 60000)
  assert.equal(minuteRefresh('2026-12-17', current), 60000)
  assert.equal(minuteRefresh('2026-12-18', current), 60000)
  assert.equal(minuteRefresh('2026-12-20', current), false)
})

test('endpoint labels are spaced on large and narrow plots', () => {
  assert.deepEqual(minuteTicks(0, 300), [])
  assert.deepEqual(minuteTicks(1, 150), [0])
  assert.deepEqual(minuteTicks(722, 70), [721])
  for (const count of [2, 30, 60, 721, 722, 1440, 1500]) {
    for (const width of [125, 245, 540, 720]) {
      const ticks = minuteTicks(count, width)
      assert.equal(ticks[0], 0)
      assert.equal(ticks.at(-1), count - 1)
      for (let i = 1; i < ticks.length; i++) {
        assert.ok((ticks[i] - ticks[i - 1]) * width / (count - 1) > 60)
      }
    }
  }
})
