import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { CheckCircle2 } from 'lucide-react'
import { Card } from './ui'
import { api, coreVersions, type SystemInfo, type User } from '@/lib/api'
import { isNewer } from '@/lib/versions'

const releaseInterval = 60 * 60_000
const item = 'flex items-center justify-between gap-2 py-2 hover:underline underline-offset-4'

function Group({ title, count, children }: { title: string; count: number; children: ReactNode }) {
  if (!count) return null
  return (
    <details>
      <summary className="cursor-pointer py-2 hover:underline">
        <b className="float-right tabular-nums">{count}</b>{title}
      </summary>
      <div className="max-h-48 overflow-auto pl-4">{children}</div>
    </details>
  )
}

type Props = { users?: User[]; system?: SystemInfo; failed: boolean; onlinePending: boolean; checkedAt: number }

export function AttentionCard({ users, system, failed, onlinePending, checkedAt }: Props) {
  const { t, i18n } = useTranslation()
  const nodes = useQuery({ queryKey: ['nodes'], queryFn: api.nodes.list, refetchInterval: 30_000 })
  const releases = { staleTime: releaseInterval, refetchInterval: releaseInterval, retry: false } as const
  const panel = useQuery({ queryKey: ['update'], queryFn: () => api.update.status(false), ...releases })
  const cores = useQuery({ queryKey: ['core-versions'], queryFn: coreVersions.list, ...releases })
  const remote = nodes.data ?? []
  const offline = remote.filter(n => !n.online && n.lastSeen && !n.lastSeen.startsWith('0001'))
  const errors = remote.filter(n => n.applyError)
  const localError = system?.sync?.lastError
  const stopped = system?.localAgent?.cores?.filter(c => !c.running && c.message) ?? []
  const remoteStopped = remote.flatMap(n => !n.online ? [] :
    (n.health?.cores ?? []).filter(c => !c.running && c.message).map(c => ({ node: n, core: c })))
  const now = Date.now()
  const expiring = (users ?? []).filter(u => {
    const until = u.expireAt && Date.parse(u.expireAt)
    return u.enabled && until && until > now && until <= now + 7 * 86400_000
  }).sort((a,b) => Date.parse(a.expireAt!) - Date.parse(b.expireAt!))
  const quota = (users ?? []).filter(u => u.enabled && u.status !== 'expired' && u.trafficLimit > 0 && u.trafficUsed >= u.trafficLimit * 0.9)
  const versions = cores.data?.supported ? cores.data.cores ?? [] : []
  const newer = versions.filter(c => !c.error && isNewer(c.latest, c.current))
  const latest = panel.data?.latest?.tag
  const update = latest && panel.data && !panel.data.error ? isNewer(latest, panel.data.current) : undefined
  const pending = onlinePending || nodes.isPending || panel.isPending || cores.isPending || (!failed && (!system || !users))
  const incomplete = failed || nodes.isError || panel.isError || cores.isError || panel.data?.error ||
    versions.some(c => c.error || isNewer(c.latest, c.current) === undefined) || (panel.data && update === undefined)
  const clear = !(offline.length || errors.length || localError || stopped.length || remoteStopped.length || expiring.length || quota.length || newer.length || update)
  const last = Math.min(checkedAt, nodes.dataUpdatedAt)
  return (
    <Card>
      <h2 className="font-semibold">{t('dashboard.attention')}</h2>
      <div className="mt-3 divide-y text-sm">
        <Group title={t('dashboard.offlineNodes')} count={offline.length}>
          {offline.map(n => <Link className={item} key={n.id} to="/nodes" hash={'node-' + n.id}>{n.name}</Link>)}
        </Group>
        <Group title={t('dashboard.syncErrors')} count={errors.length + Number(!!localError)}>
          {localError && <Link className={item} to="/logs">{system?.localAgent?.hostname || t('dashboard.server')}</Link>}
          {errors.map(n => <Link className={item} key={n.id} to="/nodes" hash={'node-' + n.id}>{n.name}</Link>)}
        </Group>
        {stopped.map(c => <Link key={c.name} className={item} to="/logs">{c.name} · {t('dashboard.coreStopped')}</Link>)}
        <Group title={t('dashboard.remoteStopped')} count={remoteStopped.length}>
          {remoteStopped.map(({ node, core }) => (
            <Link key={node.id + '-' + core.name} className="block py-2 wrap-anywhere hover:underline" to="/nodes" hash={'node-' + node.id}>
              {node.name} · {core.name}
              <span className="block text-xs text-muted-foreground">{core.message}</span>
            </Link>
          ))}
        </Group>
        <Group title={t('dashboard.expiringSoon')} count={expiring.length}>
          {expiring.map(u => <Link className={item} key={u.id} to="/users" search={{ user: u.id }}>
            <span className="truncate">{u.name}</span>
            <time className="shrink-0">{new Date(u.expireAt!).toLocaleDateString(i18n.language)}</time>
          </Link>)}
        </Group>
        <Group title={t('dashboard.nearQuota')} count={quota.length}>
          {quota.map(u => <Link className={item} key={u.id} to="/users" search={{ user: u.id }}>
            <span className="truncate">{u.name}</span><span>{Math.floor(100 * u.trafficUsed / u.trafficLimit)}%</span>
          </Link>)}
        </Group>
        {!!newer.length && <Link className={item} to="/settings" hash="core-update">{t('dashboard.coreUpdates')}<b>{newer.length}</b></Link>}
        {update && <Link className={item} to="/settings" hash="panel-update">{t('dashboard.panelUpdate')}<b>{latest}</b></Link>}
      </div>
      <div aria-live="polite" className="mt-3 text-sm">
        {incomplete ? <p>{t('dashboard.incomplete')}</p> : pending ? <p>{t('common.loading')}</p> :
          clear && <p className="flex items-center gap-2"><CheckCircle2 size={18} className="text-success"/>{t('dashboard.allGood')}</p>}
      </div>
      {!!last && !failed && !nodes.isError && <p className="mt-3 text-xs text-muted-foreground">
        {t('dashboard.checked', { time: new Date(last).toLocaleTimeString(i18n.language) })}
      </p>}
    </Card>
  )
}
