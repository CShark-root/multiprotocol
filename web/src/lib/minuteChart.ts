import type { DayTraffic, MinuteTraffic } from './api'

// Trust the actual server cutoff, including a partial day across a DST change.
// Older API versions only provide calendar dates.
export function canSelect(day: string, rows?: DayTraffic[]): boolean {
  const serverDay = rows?.at(-1)?.day
  if (!serverDay) return false
  const inWindow = rows?.find(row => row.day === day)?.inMinuteWindow
  if (inWindow !== undefined) return inWindow
  const age = Date.parse(serverDay) - Date.parse(day)
  return age >= 0 && age <= 7 * 86_400_000
}

// Keep chart dates in the server's calendar even when the viewer is abroad.
// Older API versions omit the offset, so explicitly fall back to local time.
export function wallClock(point: MinuteTraffic) {
  const instant = new Date(point.minute * 1000)
  const offset = point.offset ?? -instant.getTimezoneOffset()
  return new Date(instant.getTime() + offset * 60_000)
}

export function zoneLabel(offset: number) {
  const n = Math.abs(offset)
  return 'UTC' + (offset < 0 ? '−' : '+') + String(Math.floor(n / 60)).padStart(2, '0') + ':' + String(n % 60).padStart(2, '0')
}

export function completeDay(rows: MinuteTraffic[], day: string) {
  if (!rows.length || rows[0].offset === undefined) return false
  const first = wallClock(rows[0]).toISOString()
  const last = wallClock(rows[rows.length - 1]).toISOString()
  return first.startsWith(day + 'T00:00') && last.startsWith(day + 'T23:59')
}

// The endpoints follow the two edges of the data window. A fixed stride can
// otherwise put the penultimate label just one sample before the last.
export function minuteTicks(count: number, width: number) {
  if (count < 1) return []
  const intervals = Math.min(count - 1, Math.floor(width / 90))
  if (intervals <= 0) return [count - 1]
  return Array.from({ length: intervals + 1 }, (_, i) => Math.round(i * (count - 1) / intervals))
}

// The server keeps 168 hours, not seven calendar days. A 25-hour day can
// bring the start of the rolling window into the sixth previous date.
export function minuteRefresh(day?: string | null, serverDay?: string) {
  if (!day || !serverDay) return 60_000
  const age = Date.parse(serverDay) - Date.parse(day)
  return age === 0 || age >= 6 * 86_400_000 ? 60_000 : false
}
