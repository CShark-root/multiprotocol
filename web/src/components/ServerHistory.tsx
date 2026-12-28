import { useState, type ReactNode } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { History } from 'lucide-react'
import { api, type ServerHistory, type ServerHistoryPeriod } from '@/lib/api'
import { formatBitrate, formatDuration } from '@/lib/utils'
import { Button, Dialog, Select } from './ui'

const metrics = ['cpu', 'load', 'memory', 'disk', 'rx', 'tx', 'uptime'] as const
type Metric = typeof metrics[number]
const periods = { '1h': 'hour', '6h': 'six', '24h': 'day', '7d': 'week', '30d': 'month' } as const

type HistoryProps = { node?: number; name?: string; metric?: Metric; children?: ReactNode }

export function HistoryButton({ node = 0, name, metric = 'cpu', children }: HistoryProps) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const title = t('serverHistory.title')
  const label = title + ' · ' + (name || (children ? t(`serverHistory.${metric}`) : t('servers.thisServer')))
  return (
    <>
      {children ? (
        <div className="relative min-w-0 [&>div]:h-full">
          {children}
          <button type="button" aria-label={label} aria-haspopup="dialog" title={title}
            className="absolute inset-0 cursor-pointer rounded-lg hover:ring-1 hover:ring-ring" onClick={() => setOpen(true)} />
        </div>
      ) : (
        <Button size="sm" variant="ghost" aria-label={label} aria-haspopup="dialog" onClick={() => setOpen(true)}>
          <History className="size-4" />{title}
        </Button>
      )}
      {open && <Dialog open title={title} description={name || t('servers.thisServer')} onClose={() => setOpen(false)}>
        <HistoryView node={node} initial={metric} />
      </Dialog>}
    </>
  )
}

function HistoryView({ node, initial }: { node: number; initial: Metric }) {
  const { t } = useTranslation()
  const [period, setPeriod] = useState<ServerHistoryPeriod>('1h')
  const [metric, setMetric] = useState(initial)
  const q = useQuery({
    enabled: metric !== 'uptime',
    queryKey: ['server-history', node, period],
    queryFn: () => api.serverHistory(node, period),
    staleTime: 15_000,
    refetchInterval: 60_000,
  })
  return (
    <div className="history-view space-y-4 text-sm">
      <div className="flex flex-wrap gap-1" role="group" aria-label={t('serverHistory.period')}>
        {(Object.keys(periods) as ServerHistoryPeriod[]).map(id => (
          <Button key={id} size="sm" variant={id === period ? 'primary' : 'ghost'} aria-pressed={id === period} onClick={() => setPeriod(id)}>
            {t(`serverHistory.${periods[id]}`)}
          </Button>
        ))}
      </div>
      <Select aria-label={t('serverHistory.metric')} value={metric} onChange={e => setMetric(e.target.value as Metric)}>
        {metrics.map(id => <option key={id} value={id}>{t(`serverHistory.${id}`)}</option>)}
      </Select>
      {metric === 'uptime' ? <UptimeView node={node} period={period} /> : q.isPending ? <p role="status">{t('common.loading')}</p> : q.isError ? (
        <div role="alert" className="flex flex-wrap items-center gap-2">
          {t('common.error')}
          <Button size="sm" variant="secondary" disabled={q.isFetching} onClick={() => q.refetch()}>{t('common.retry')}</Button>
        </div>
      ) : !q.data.buckets.length ? <p>{t('serverHistory.empty')}</p> :
        <HistoryPlot key={period + metric} data={q.data} metric={metric} />}
    </div>
  )
}

function UptimeView({ node, period }: { node: number; period: ServerHistoryPeriod }) {
  const { t, i18n } = useTranslation()
  const q = useQuery({
    queryKey: ['uptime-history', node, period],
    queryFn: () => api.uptimeHistory(node, period),
    staleTime: 15_000,
    refetchInterval: 60_000,
  })
  if (q.isPending) return <p role="status">{t('common.loading')}</p>
  if (q.isError) return <div role="alert">{t('common.error')} <Button size="sm" onClick={() => q.refetch()}>{t('common.retry')}</Button></div>
  const report = q.data
  if (!report.latest) return <p>{t('serverHistory.empty')}</p>
  const stamp = new Intl.DateTimeFormat(i18n.language, { dateStyle: 'medium', timeStyle: 'short' })
  const time = (ts: number) => stamp.format(ts * 1000)
  return <>
    <div>
      <strong className="text-2xl font-semibold">{formatDuration(report.seconds, i18n.language)}</strong>
      <p className="mt-1">{t('serverHistory.boot', { time: time(report.latest - report.seconds) })}</p>
      <p className="text-xs text-muted-foreground">{t('serverHistory.lastSample')} · {time(report.latest)}</p>
    </div>
    <dl className="space-y-2 border-y py-3">
      <div className="flex justify-between gap-2"><dt>{t('serverHistory.restartCount')}</dt><dd className="font-semibold">{report.restarts}</dd></div>
      <div className="flex justify-between gap-2"><dt>{t('serverHistory.missingMinutes')}</dt><dd className="font-semibold">{report.missing}</dd></div>
    </dl>
    {report.total > report.events.length && <p>{t('serverHistory.recentEvents', { count: report.total })}</p>}
    {!!report.events.length && <ul className="max-h-48 space-y-3 overflow-auto">
      {report.events.map(e => <li key={e.kind + e.start} className="flex flex-wrap justify-between gap-x-3">
        <span>{t(e.kind === 'restart' ? 'serverHistory.restartEvent' : 'serverHistory.gapEvent')}</span>
        <span className="text-muted-foreground">{time(e.start)}{e.kind === 'gap' && ' – ' + time(e.end)}</span>
      </li>)}
    </ul>}
    <p className="text-xs text-muted-foreground">{t('serverHistory.gapHint')}</p>
  </>
}

function HistoryPlot({ data, metric }: { data: ServerHistory; metric: Exclude<Metric, 'uptime'> }) {
  const { t, i18n } = useTranslation()
  const { from, end, step, buckets } = data
  const [selected, setSelected] = useState<number | null>(null)
  const [table, setTable] = useState(false)
  const count = (end - from) / step
  const available = buckets.filter(b => b[metric] != null).map(b => b.start).sort((a,b) => a-b)
  const current = selected !== null && available.includes(selected) ? selected : available.at(-1) ?? from
  const index = (current - from) / step
  const position = available.indexOf(current)
  const pick = (el: HTMLDivElement, x: number) => {
    const rect = el.getBoundingClientRect()
    const ts = from + Math.floor((x - rect.left) * count / rect.width) * step
    setSelected(available.reduce((a,b) => Math.abs(b-ts) < Math.abs(a-ts) ? b : a))
  }
  const byTime = new Map(buckets.map(b => [b.start, b]))
  const times = Array.from({ length: count }, (_, i) => from + i * step)
  const point = byTime.get(current)
  const pct = metric === 'cpu' || metric === 'load' || metric === 'memory' || metric === 'disk'
  const lng = i18n.language
  const label = (v?: number | null) => v == null ? t('serverHistory.missing') : pct
    ? v.toLocaleString(lng, { maximumFractionDigits: 1 }) + '%'
    : formatBitrate(v, lng)
  const stamp = new Intl.DateTimeFormat(lng, { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })
  const time = (ts: number) => stamp.format(ts * 1000)
  if (!available.length) return <p>{t('serverHistory.noMetric')}</p>
  const values = buckets.flatMap(b => b[metric] == null ? [] : [b[metric]])
  const max = Math.max(pct ? 100 : 1, ...values)
  const restarts = buckets.reduce((sum, b) => sum + b.restarts, 0)
  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-baseline gap-x-3">
          <strong className="text-2xl font-semibold tracking-tight tabular-nums">{label(point?.[metric])}</strong>
          {point && <span className="text-xs text-muted-foreground">{time(current)}</span>}
        </div>
        <button type="button" className="text-xs text-primary hover:underline" onClick={() => setTable(!table)}>
          {table ? t('chart.asChart') : t('chart.asTable')}
        </button>
      </div>
      {table ? (
        <div className="max-h-60 overflow-auto">
          <table className="w-full text-xs tabular-nums">
            <thead><tr className="text-left"><th>{t('serverHistory.point')}</th><th className="text-right">{t(`serverHistory.${metric}`)}</th></tr></thead>
            <tbody>{times.slice().reverse().map(ts => (
              <tr className="border-t" key={ts}><td className="py-2">{time(ts)}</td><td className="text-right">{label(byTime.get(ts)?.[metric])}</td></tr>
            ))}</tbody>
          </table>
        </div>
      ) : (
        <div className="space-y-2">
          <div className="text-xs text-muted-foreground">{label(max)}</div>
          <div className="relative h-44 cursor-crosshair touch-pan-y border-y" tabIndex={0} role="slider"
            aria-label={t('serverHistory.point')} aria-valuemin={0} aria-valuemax={available.length - 1}
            aria-valuenow={position} aria-valuetext={time(current) + ' · ' + label(point?.[metric])}
            onKeyDown={e => {
              const moves: Record<string,number> = { ArrowLeft:-1, ArrowDown:-1, ArrowRight:1, ArrowUp:1, Home:-position, End:available.length }
              if (!Object.hasOwn(moves,e.key)) return
              e.preventDefault()
              setSelected(available[Math.max(0, Math.min(available.length-1, position+moves[e.key]))])
            }}
            onPointerMove={e => pick(e.currentTarget,e.clientX)}
            onPointerDown={e => pick(e.currentTarget,e.clientX)}
            onPointerLeave={e => { if (e.pointerType === 'mouse') setSelected(null) }}>
            <svg aria-hidden className="size-full" viewBox={`0 0 ${count} 100`} preserveAspectRatio="none">
              {[25,50,75].map(y => <line key={y} x2={count} y1={y} y2={y} stroke="var(--border)" vectorEffect="non-scaling-stroke" strokeDasharray="3 4" />)}
              {times.map((ts,i) => {
                const value = byTime.get(ts)?.[metric]
                if (value == null) return null
                const y = 99 - value * 98 / max
                const next = byTime.get(ts+step)?.[metric]
                const y2 = next == null ? y : 99 - next * 98 / max
                const x = i + .5
                const right = next == null ? x+.45 : x+1
                return <g key={ts}>
                  <path d={`M${x} 100 V${y} L${right} ${y2} V100Z`} fill="var(--chart)" opacity=".12"/>
                  <line x1={x} y1={y} x2={right} y2={y2} stroke="var(--chart)" strokeWidth={2} strokeLinecap="round" vectorEffect="non-scaling-stroke"/>
                </g>
              })}
            </svg>
            <div className="absolute inset-y-0 border-l border-primary/60" style={{left: (index+.5)*100/count+'%'}}>
              <span className="absolute size-3 -translate-1/2 rounded-full border-2 border-card bg-primary" style={{top: 99-(point?.[metric] ?? 0)*98/max+'%'}}/>
            </div>
          </div>
          <div className="flex flex-wrap justify-between gap-1 text-xs text-muted-foreground">
            <span>{time(from)}</span><span>{time(end - 60)}</span>
          </div>
          {step > 60 && <div className="text-xs text-muted-foreground">{t('serverHistory.samples', { n: point?.count ?? 0, total: step / 60 })}</div>}
        </div>
      )}
      {restarts > 0 && <p className="text-xs text-warning">{t('serverHistory.restarts', { n: restarts })}</p>}
      <p className="text-xs text-muted-foreground">
        {t('serverHistory.hint', { minutes: step / 60 })} {metric === 'load' && t('serverHistory.loadHint')}
      </p>
    </>
  )
}
