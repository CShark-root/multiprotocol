import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { canSelect, minuteRefresh } from '@/lib/minuteChart'
import { Button, Card } from './ui'
import { TrafficChart } from './TrafficChart'
import { MinuteTrafficChart } from './MinuteTrafficChart'

export function DashboardTraffic() {
  const { t, i18n } = useTranslation()
  const [day, setDay] = useState<string | null>(null)
  const days = useQuery({ queryKey: ['traffic', 30], queryFn: () => api.trafficByDay(30), refetchInterval: 60_000 })
  const settings = useQuery({ queryKey: ['settings', 'traffic'], queryFn: api.settings.traffic })
  const detailed = settings.isSuccess && settings.data.detailed
  const serverDay = days.data?.at(-1)?.day
  const historyExpired = !!day && !!serverDay && !canSelect(day, days.data)
  const minutes = useQuery({
    queryKey: ['traffic-minutes', 'all', day],
    queryFn: () => api.trafficMinutes(day!),
    enabled: detailed && !!day && !historyExpired,
    refetchInterval: minuteRefresh(day, serverDay),
  })

  const retry = (query: typeof days | typeof minutes | typeof settings, message: string) => (
    <div role="alert" className="flex flex-wrap items-center gap-2 text-sm text-destructive">
      {message}
      <Button size="sm" variant="secondary" disabled={query.isFetching} onClick={() => query.refetch()}>
        {t('common.retry')}
      </Button>
    </div>
  )
  const loading = <p role="status" className="min-h-44 text-sm text-muted-foreground">{t('common.loading')}</p>

  if (day) {
    const date = new Date(day + 'T00:00:00').toLocaleDateString(i18n.language, { dateStyle: 'long' })
    return (
      <Card>
        <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
          <h2 className="font-semibold">{t('chart.minuteDay', { day: date })}</h2>
          <Button size="sm" variant="secondary" onClick={() => setDay(null)}>{t('chart.backToDays')}</Button>
        </div>
        {settings.isError ? retry(settings, t('chart.settingsError'))
          : settings.isPending ? loading
          : !detailed ? <p>{t('users.detailedOff')}</p>
          : historyExpired ? <p>{t('users.historyExpired')}</p>
          : minutes.isError ? retry(minutes, t('chart.unavailable'))
          : minutes.isPending ? loading
          : !minutes.data.some(p => p.up || p.down) ? <p className="text-sm text-muted-foreground">{t('chart.noSamples')}</p>
          : <MinuteTrafficChart day={day} data={minutes.data} />}
      </Card>
    )
  }

  return (
    <Card>
      <h2 className="font-semibold">{t('dashboard.traffic')}</h2>
      <p className="mb-4 text-xs text-muted-foreground">
        {t('dashboard.trafficHint')} {detailed && !!days.data?.length && t('chart.selectRecent')}
      </p>
      {settings.isError && retry(settings, t('chart.settingsError'))}
      {days.isError ? retry(days, t('chart.unavailable'))
        : days.isPending ? loading
        : days.data.length ? (
          <TrafficChart data={days.data} onSelect={detailed ? setDay : undefined}
            canSelect={date => canSelect(date, days.data)} />
        ) : <p className="text-sm text-muted-foreground">{t('chart.noDays')}</p>}
    </Card>
  )
}
