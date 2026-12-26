// Accept release tags with an optional "v". Build metadata does not affect precedence.
function parseVersion(value: string) {
  const match = /^v?(\d+(?:\.\d+)*)(?:-([0-9a-z-]+(?:\.[0-9a-z-]+)*))?(?:\+[0-9a-z.-]+)?$/i.exec(value.trim())
  if (!match) return undefined
  return { numbers: match[1].split('.').map(Number), pre: match[2]?.split('.') }
}

// An unknown comparison must not be presented as an up-to-date release.
export function isNewer(latest: string, current: string): boolean | undefined {
  const a = parseVersion(latest)
  const b = parseVersion(current)
  if (!a || !b) return undefined
  for (let i = 0; i < Math.max(a.numbers.length, b.numbers.length); i++) {
    const diff = (a.numbers[i] ?? 0) - (b.numbers[i] ?? 0)
    if (diff !== 0) return diff > 0
  }
  if (!a.pre || !b.pre) return !a.pre && !!b.pre
  for (let i = 0; i < Math.min(a.pre.length, b.pre.length); i++) {
    const x = a.pre[i], y = b.pre[i]
    if (x === y) continue
    const nx = /^\d+$/.test(x), ny = /^\d+$/.test(y)
    if (nx !== ny) return ny
    return nx ? Number(x) > Number(y) : x > y
  }
  return a.pre.length > b.pre.length
}

// Unknown or development builds must not block a manual update.
export function versionAtLeast(current: string, reference: string): boolean {
  return isNewer(reference, current) === false
}
