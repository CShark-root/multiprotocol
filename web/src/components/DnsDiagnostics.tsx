import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { ChevronDown } from 'lucide-react'
import { api, ApiError, type DnsCheck } from '@/lib/api'
import { Button, Field, Input, Select } from './ui'

type Entry = DnsCheck & { time: Date }

export function DnsDiagnostics() {
  const { t, i18n } = useTranslation()
  const [open, setOpen] = useState(false)
  const [domain, setDomain] = useState('')
  const [type, setType] = useState<DnsCheck['type']>('A')
  const [history, setHistory] = useState<Entry[]>([])
  const [selected, setSelected] = useState(0)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<'badInput' | 'limit' | 'canceled' | 'failed' | null>(null)
  const current = useRef<AbortController | null>(null)
  const result = history[selected]
  const time = (entry: Entry) => entry.time.toLocaleTimeString(i18n.language)

  useEffect(() => () => {
    current.current?.abort()
    current.current = null
  }, [])

  async function check(event: FormEvent) {
    event.preventDefault()
    if (!domain.trim() || current.current) return
    const controller = new AbortController()
    current.current = controller
    setBusy(true)
    setError(null)
    try {
      const data = await api.routing.checkDNS(domain.trim(), type, controller.signal)
      controller.signal.throwIfAborted()
      setHistory(entries => [{ ...data, time: new Date() }, ...entries].slice(0, 5))
      setSelected(0)
    } catch (e) {
      if (current.current !== controller) return
      if (controller.signal.aborted) setError('canceled')
      else if (e instanceof ApiError && e.status === 429) setError('limit')
      else if (e instanceof ApiError && e.status === 400) setError('badInput')
      else setError('failed')
    } finally {
      if (current.current === controller) {
        current.current = null
        setBusy(false)
      }
    }
  }

  return (
    <div className="mt-4">
      <Button variant="secondary" size="sm" aria-expanded={open} onClick={() => setOpen(v => !v)}>
        {t('dnsCheck.title')}
        <ChevronDown aria-hidden className={open ? 'size-4 rotate-180' : 'size-4'} />
      </Button>
      {open && (
        <div className="mt-3 space-y-3">
          <p className="text-sm text-muted-foreground">{t('dnsCheck.hint')}</p>
          <form onSubmit={check} className="flex flex-wrap items-end gap-3">
            <Field label={t('dnsCheck.domain')} className="min-w-0 flex-[1_1_220px]">
              {id => <Input id={id} disabled={busy} value={domain} onChange={e => setDomain(e.target.value)}
                required maxLength={253} placeholder="example.com" autoCapitalize="none" autoComplete="off" spellCheck={false} />}
            </Field>
            <Field label={t('dnsCheck.type')}>
              {id => <Select id={id} disabled={busy} value={type} onChange={e => setType(e.target.value as DnsCheck['type'])}>
                <option value="A">A (IPv4)</option>
                <option value="AAAA">AAAA (IPv6)</option>
              </Select>}
            </Field>
            {busy ? <Button type="button" variant="secondary" onClick={() => current.current?.abort()}>{t('common.cancel')}</Button>
              : <Button type="submit" disabled={!domain.trim()}>{t('dnsCheck.run')}</Button>}
          </form>
          {busy && <p role="status" className="text-sm text-muted-foreground">{t('dnsCheck.wait')}</p>}
          {error && <p role="alert" className="text-sm text-destructive">{t(`dnsCheck.${error}`)}</p>}
          {result && (
            <div className="space-y-2" aria-live="polite">
              <Field label={t('dnsCheck.history')}>
                {id => (
                  <Select id={id} value={selected} onChange={e => setSelected(Number(e.target.value))}>
                    {history.map((entry, i) => <option key={i} value={i}>{time(entry)} · {entry.domain} · {entry.type}</option>)}
                  </Select>
                )}
              </Field>
              <dl className="divide-y text-sm">
                {result.results.map(row => (
                  <div key={row.provider} className="grid gap-x-3 gap-y-1 py-2 sm:grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)]">
                    <dt>{t(`routing.dnsUpstreams.${row.provider}`)}</dt>
                    <dd className="tabular-nums text-muted-foreground">{t('dnsCheck.ms', { n: row.elapsedMs })}</dd>
                    <dd className={row.status === 'ok' ? 'font-mono text-xs wrap-anywhere' : 'text-muted-foreground'}>
                      {row.status === 'ok' ? row.answers.join(', ') : t(`dnsCheck.${row.status}`)}
                    </dd>
                  </div>
                ))}
              </dl>
            </div>
          )}
        </div>
      )}
    </div>
  )
}
