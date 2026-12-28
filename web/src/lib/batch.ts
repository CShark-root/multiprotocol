export type Naming = { mode: 'generate' | 'list'; prefix: string; start: string; count: string; list: string }
export const initialNaming: Naming = { mode: 'generate', prefix: 'user-', start: '1', count: '10', list: '' }

export function batchNames({ mode, prefix, start, count, list }: Naming) {
  if (mode === 'list') return list.split(/\r?\n/).map(s => s.trim()).filter(Boolean)
  if (!/^\d{1,9}$/.test(start) || !/^\d+$/.test(count) || Number(count) > 200) return []
  return Array.from({ length: Number(count) }, (_, i) => prefix.trim() + String(Number(start) + i).padStart(start.length, '0'))
}

export function nameIssue(names: string[], existing: string[]) {
  if (!names.length || names.length > 200) return { error: 'countError' }
  // Match SQLite NOCASE, which folds ASCII only.
  const key = (name: string) => name.replace(/[A-Z]/g, c => c.toLowerCase())
  const taken = new Set(existing.map(key))
  const seen = new Set<string>()
  for (const name of names) {
    if (!/^[\p{L}\p{N}_.-]{1,64}$/u.test(name)) return { error: 'invalid', name: name.slice(0, 65) }
    const normalized = key(name)
    if (taken.has(normalized)) return { error: 'taken', name }
    if (seen.has(normalized)) return { error: 'duplicate', name }
    seen.add(normalized)
  }
}

export function subscriptionCSV(users: { id: number; name: string; subscriptionUrl: string }[]) {
  const quote = (value: string) => {
    const safe = /^[\s\uFEFF]*[=+@-]/.test(value) ? "'" + value : value
    return '"' + safe.replaceAll('"', '""') + '"'
  }
  return '\uFEFFid,name,subscriptionUrl\r\n' + users.map(u =>
    [String(u.id), quote(u.name), quote(u.subscriptionUrl)].join(',')
  ).join('\r\n') + '\r\n'
}
