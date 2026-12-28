import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api, basePath, ApiError } from '@/lib/api'
import { Button } from './ui'

type Report = Awaited<ReturnType<typeof api.routing.exposure>>

export function BrowserDNS() {
  const { t } = useTranslation()
  const controller = useRef<AbortController | null>(null)
  const [busy, setBusy] = useState(false)
  const [reports, setReports] = useState<Report[]>([])
  const [error, setError] = useState('')
  useEffect(() => () => controller.current?.abort(), [])

  async function run() {
    if (controller.current) return
    const task = new AbortController()
    controller.current = task
    setBusy(true)
    setError('')
    const probe = document.createElement('iframe')
    try {
      const { testId } = await api.routing.exposure('', task.signal)
      task.signal.throwIfAborted()
      probe.hidden = true
      probe.referrerPolicy = 'no-referrer'
      probe.src = basePath + 'api/routing/dns/probe/' + encodeURIComponent(testId)
      document.body.appendChild(probe)
      await new Promise<void>(resolve => {
        const timer = setTimeout(resolve, 4500)
        task.signal.addEventListener('abort', () => { clearTimeout(timer); resolve() }, { once: true })
      })
      task.signal.throwIfAborted()
      const report = await api.routing.exposure(testId, task.signal)
      if (!report.resolvers?.length) setError(t('localDNS.empty'))
      else setReports(old => [report, ...old].slice(0, 2))
    } catch (e) {
      if (!task.signal.aborted) setError(t(e instanceof ApiError && e.status === 429 ? 'dnsCheck.limit' : 'localDNS.failed'))
    } finally {
      probe.remove()
      controller.current = null
      setBusy(false)
    }
  }

  return (
    <section className="mt-4 border-t pt-4 text-sm">
      <h3 className="text-sm font-medium">{t('localDNS.leak')}</h3>
      <p className="my-3 text-xs text-muted-foreground">{t('localDNS.privacy')}</p>
      <Button size="sm" variant="secondary" onClick={() => busy ? controller.current?.abort() : run()}>
        {t(busy ? 'common.cancel' : 'localDNS.run')}
      </Button>
      <div aria-live="polite">
        {busy && <p className="mt-2">{t('localDNS.running')}</p>}
        {error && <p className="mt-2 text-destructive">{error}</p>}
        {reports.map((report, i) => (
          <div className="mt-3" key={report.testId}>
            <strong>{t(i || error || busy ? 'localDNS.previous' : 'localDNS.current')}</strong>
            <ul className="mt-1 max-h-44 divide-y overflow-auto">
              {report.resolvers?.map(r => (
                <li key={r.ip} className="flex flex-wrap justify-between gap-1 py-1.5 text-xs [overflow-wrap:anywhere]">
                  <span>{[r.operator || r.org, r.country].filter(Boolean).join(' · ')}</span>
                  <span className="font-mono">{r.ip}</span>
                </li>
              ))}
            </ul>
            {(report.incomplete || report.truncated) && <p>{t('localDNS.partial')}</p>}
          </div>
        ))}
        {reports.length > 0 && <p className="mt-2 text-xs text-muted-foreground">{t('localDNS.explain')}</p>}
      </div>
    </section>
  )
}
