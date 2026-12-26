import type { LogEntry } from './api'

// The hub publishes rows before SQLite assigns their IDs. SQLite stores
// timestamps in milliseconds, while the stream can have nanosecond precision.
function fingerprint(e: LogEntry) {
  const fields = Object.entries(e.fields ?? {}).sort(([a], [b]) => a.localeCompare(b))
  return JSON.stringify([Date.parse(e.ts), e.level, e.source, e.msg, fields])
}

// Index each snapshot once. During a busy stream only the bounded live
// buffer needs to be scanned on each update.
export function indexLogHistory(history: LogEntry[], hasOlder: boolean) {
  const ids = new Set<number>()
  const counts = new Map<string, number>()
  for (const row of history) {
    ids.add(row.id)
    const key = fingerprint(row)
    counts.set(key, (counts.get(key) ?? 0) + 1)
  }
  const oldest = hasOlder && history.length ? Date.parse(history[history.length - 1].ts) : -Infinity
  return (live: LogEntry[]) => {
    if (!live.length) return history
    // Match occurrences one for one, rather than dropping repeated real events.
    const seen = new Map<string, number>()
    const seenIds = new Set<number>()
    const pending = live.filter(row => {
      // Older entries from before a long outage belong on subsequent pages.
      if (Date.parse(row.ts) < oldest) return false
      if (row.id > 0) {
        if (ids.has(row.id) || seenIds.has(row.id)) return false
        seenIds.add(row.id)
        return true
      }
      const key = fingerprint(row)
      const n = (seen.get(key) ?? 0) + 1
      seen.set(key, n)
      return n > (counts.get(key) ?? 0)
    })
    return [...pending, ...history]
  }
}
