import { useState, type ReactNode } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { History } from 'lucide-react'
import { api, type ServerHistory, type ServerHistoryPeriod } from '@/lib/api'
import { formatBitrate, formatDuration } from '@/lib/utils'
import { Button, Dialog, Select } from './ui'

const metrics = ['load', 'memory', 'disk', 'rx', 'tx', 'uptime'] as const
type Metric = typeof metrics[number]
const periods = { '1h': 'hour', '6h': 'six', '24h': 'day', '7d': 'week', '30d': 'month' } as const

type HistoryProps = { node?: number; name?: string; metric?: Metric; children?: ReactNode }

export function HistoryButton({ node = 0, name, metric = 'load', children }: HistoryProps) {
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
            className="absolute inset-0 cursor-pointer rounded-2xl hover:ring-1 hover:ring-ring" onClick={() => setOpen(true)} />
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
    queryKey: ['server-history', node, period],
    queryFn: () => api.serverHistory(node, period),
    staleTime: 15_000,
    refetchInterval: 60_000,
  })
  return (
    <div className="space-y-4 text-sm">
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
      {q.isPending ? <p role="status">{t('common.loading')}</p> : q.isError ? (
        <div role="alert" className="flex flex-wrap items-center gap-2">
          {t('common.error')}
          <Button size="sm" variant="secondary" disabled={q.isFetching} onClick={() => q.refetch()}>{t('common.retry')}</Button>
        </div>
      ) : !q.data.buckets.length ? <p>{t('serverHistory.empty')}</p> :
        <HistoryPlot key={period + metric} data={q.data} metric={metric} />}
    </div>
  )
}

function HistoryPlot({ data, metric }: { data: ServerHistory; metric: Metric }) {
  const { t, i18n } = useTranslation()
  const { from, end, step, buckets } = data
  const [selected, setSelected] = useState<number | null>(null)
  const [table, setTable] = useState(false)
  const count = (end - from) / step
  const index = selected === null ? count - 1 : Math.max(0, Math.min(count - 1, Math.floor((selected - from) / step)))
  const byTime = new Map(buckets.map(b => [b.start, b]))
  const times = Array.from({ length: count }, (_, i) => from + i * step)
  const point = byTime.get(times[index])
  const pct = metric === 'load' || metric === 'memory' || metric === 'disk'
  const lng = i18n.language
  const label = (v?: number | null) => v == null ? t('serverHistory.missing') : pct
    ? v.toLocaleString(lng, { maximumFractionDigits: 1 }) + '%'
    : metric === 'uptime' ? formatDuration(Math.round(v), lng) : formatBitrate(v, lng)
  const stamp = new Intl.DateTimeFormat(lng, { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })
  const time = (ts: number) => stamp.format(ts * 1000)
  const values = buckets.flatMap(b => b[metric] == null ? [] : [b[metric]])
  const max = Math.max(pct ? 100 : 1, ...values)
  const restarts = buckets.reduce((sum, b) => sum + b.restarts, 0)
  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <b className="tabular-nums">{label(point?.[metric])}</b>
        <button type="button" className="text-xs text-primary hover:underline" onClick={() => setTable(!table)}>
          {table ? t('chart.asChart') : t('chart.asTable')}
        </button>
      </div>
      {!values.length ? <p>{t('serverHistory.noMetric')}</p> : table ? (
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
          <div className="relative h-32 cursor-crosshair border-y bg-muted/40"
            onPointerMove={e => {
              if (e.pointerType === 'touch') return
              const box = e.currentTarget.getBoundingClientRect()
              setSelected(from + Math.floor((e.clientX - box.left) * count / box.width) * step)
            }}
            onClick={e => {
              const box = e.currentTarget.getBoundingClientRect()
              setSelected(from + Math.floor((e.clientX - box.left) * count / box.width) * step)
            }}>
            <svg aria-hidden className="size-full" viewBox={`0 0 ${count} 100`} preserveAspectRatio="none">
              <rect x={index} y={0} width={1} height={100} fill="currentColor" opacity={0.25} />
              {buckets.map(b => {
                const value = b[metric]
                if (value == null) return null
                const height = Math.max(1, value * 100 / max)
                return <rect key={b.start} x={(b.start - from) / step} width={0.9} y={100 - height} height={height}
                  fill="var(--chart)" opacity={b.count * 60 < step ? 0.55 : 1} />
              })}
            </svg>
          </div>
          <div className="flex flex-wrap justify-between gap-1 text-xs text-muted-foreground">
            <span>{time(from)}</span><span>{time(end - 60)}</span>
          </div>
          <input type="range" min={0} max={count - 1} value={index} className="w-full accent-primary"
            aria-label={t('serverHistory.point')} aria-valuetext={time(times[index]) + ' · ' + label(point?.[metric])}
            onChange={e => setSelected(from + Number(e.target.value) * step)} />
          <div className="flex flex-wrap justify-between gap-1 text-xs tabular-nums">
            <span>{time(times[index])}</span>
            <span>{t('serverHistory.samples', { n: point?.count ?? 0, total: step / 60 })}</span>
          </div>
        </div>
      )}
      {restarts > 0 && <p className="text-xs text-warning">{t('serverHistory.restarts', { n: restarts })}</p>}
      <p className="text-xs text-muted-foreground">
        {t('serverHistory.hint', { minutes: step / 60 })} {metric === 'load' && t('serverHistory.loadHint')}
      </p>
    </>
  )
}
