import { useEffect, useMemo, useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { UsersRound, Ban, CalendarPlus, ChevronLeft, ChevronRight, CircleCheck, Clock, Gauge, Pencil, Plus, Power, QrCode, RotateCcw, Search, Trash2, UserPlus } from 'lucide-react'
import { ApiError, api, type OnlineEntry, type QuotaAction, type ResetPeriod, type User, type UserInput, type UserStatus } from '@/lib/api'
import { GiB, cn, formatBitrate, formatBytes, formatDate, fromDateInput, toDateInput } from '@/lib/utils'
import { Badge, Button, Card, Dialog, EmptyState, Field, Input, PageHeader, RowMenu, Select, Switch, Tabs, UsageRing } from '@/components/ui'
import { useNavigate, useSearch } from '@tanstack/react-router'
import { ShareRow, WireGuardRow } from '@/components/share'
import { TrafficChart } from '@/components/TrafficChart'
import { MinuteTrafficChart } from '@/components/MinuteTrafficChart'
import { canSelect, minuteRefresh } from '@/lib/minuteChart'
import { useKindLabel } from './InboundsPage'
import type { SubscriptionPreviewRow } from '@/lib/api'
import { AccessFields, AccessGroups, BatchNames, BatchResult } from './AccessGroups'
import { access, type CreatedUser } from '@/lib/access'
import { batchNames, initialNaming, nameIssue } from '@/lib/batch'

const statusTone: Record<UserStatus, 'success' | 'muted' | 'warning' | 'danger'> = {
  active: 'success',
  disabled: 'muted',
  expired: 'warning',
  limited: 'danger',
  throttled: 'warning',
}

const resetPeriods: ResetPeriod[] = ['none', 'day', 'week', 'month']

export function UsersPage() {
  const { t, i18n } = useTranslation()
  const qc = useQueryClient()
  const online = useQuery({ queryKey: ['online'], queryFn: api.online, refetchInterval: 5_000 })
  const onlineBy = useMemo(() => new Map((online.isError ? [] : online.data?.entries ?? []).map((o) => [o.userId, o])), [online.data, online.isError])
  const unknownOnline = !online.isSuccess || online.data.partial
  const groups = useQuery({ queryKey: ['access-groups'], queryFn: access.groups })
  const [manageGroups, setManageGroups] = useState(false)
  const [groupFilter, setGroupFilter] = useState('')
  const [query, setQuery] = useState('')
  const [requestedPage, setPage] = useState(0)
  const search = useSearch({ strict: false }) as { user?: number; status?: string }
  const status = search.status === 'online' || (search.status && Object.hasOwn(statusTone, search.status))
    ? search.status as 'online' | UserStatus
    : undefined
  const navigate = useNavigate()
  const [editing, setEditing] = useState<User | 'new' | null>(null)
  const [deleting, setDeleting] = useState<User | null>(null)
  const [connecting, setConnecting] = useState<User | null>(null)

  const invalidate = () => {
    void qc.invalidateQueries({ queryKey: ['users'] })
    void qc.invalidateQueries({ queryKey: ['access-groups'] })
  }
  const toggle = useMutation({
    mutationFn: (u: User) => api.users.setEnabled(u.id, !u.enabled),
    onSuccess: invalidate,
  })
  const remove = useMutation({
    mutationFn: (u: User) => api.users.remove(u.id),
    onSuccess: () => {
      setDeleting(null)
      invalidate()
    },
  })

  const groupNames = useMemo(() => new Map(groups.data?.map(g => [g.id, g.name])), [groups.data])
  const activeGroup = groupNames.has(Number(groupFilter)) || (groupFilter === 'none' && groupNames.size) ? groupFilter : ''
  const [term, setTerm] = useState('')
  useEffect(() => {
    const timer = setTimeout(() => {
      setTerm(query.trim())
      setPage(0)
    }, 200)
    return () => clearTimeout(timer)
  }, [query])
  const pageSize = 20
  const params = { page: requestedPage + 1, limit: pageSize, q: term, group: activeGroup, status }
  const users = useQuery({
    queryKey: ['users', 'page', params],
    queryFn: ({ signal }) => api.users.page(params, signal),
    placeholderData: keepPreviousData,
    gcTime: 0,
    refetchInterval: status === 'online' ? 5000 : false,
  })
  const total = users.data?.total ?? 0
  const pages = Math.max(1, Math.ceil(total / pageSize))
  const page = (users.data?.page ?? 1) - 1
  const shown = users.data?.items ?? []
  useEffect(() => {
    if (users.isSuccess && !users.isPlaceholderData && requestedPage !== page) setPage(page)
  }, [users.isSuccess, users.isPlaceholderData, requestedPage, page])
  const directory = useUserDirectory(manageGroups)
  const detail = useUserRecord(search.user)
  const details = detail.isSuccess ? detail.data : undefined
  const openDetails = (user: number) => navigate({ to: '/users', search: { user, status }, replace: true, resetScroll: false })
  const closeDetails = () => navigate({ to: '/users', search: { status }, replace: true, resetScroll: false })
  const waitingForOnline = status === 'online' && (online.isPending || online.isError)

  const lng = i18n.language
  const addButton = (
    <Button onClick={() => setEditing('new')}>
      <Plus className="h-4 w-4" />
      {t('users.add')}
    </Button>
  )

  return (
    <>
      <PageHeader title={t('users.title')} subtitle={t('users.subtitle')} actions={
        <div className="flex flex-wrap gap-2">
          <Button variant="secondary" disabled={!groups.isSuccess || !users.isSuccess} onClick={() => setManageGroups(true)}>
            <UsersRound className="size-4" />{t('accessGroups.title')}
          </Button>
          {!!users.data?.all && addButton}
        </div>
      } />
      {groups.isError && <p role="alert" className="mb-3 text-sm text-destructive">
        {t('accessGroups.unavailable')} <Button size="sm" variant="secondary" onClick={() => groups.refetch()}>{t('common.retry')}</Button>
      </p>}
      {manageGroups && (directory.isSuccess
        ? <AccessGroups users={directory.data} groups={groups.data ?? []} onClose={() => setManageGroups(false)} />
        : <Dialog open title={t('accessGroups.title')} onClose={() => setManageGroups(false)}><QueryNotice query={directory} /></Dialog>)}

      {search.user && detail.isError && (
        <div role="status" className="mb-3 flex flex-wrap items-center gap-2 text-sm">
          {detail.error instanceof ApiError && detail.error.status === 404
            ? t('auditFix.userMissing', { id: search.user }) : <QueryNotice query={detail} />}
          <Button size="sm" variant="secondary" onClick={closeDetails}>{t('common.close')}</Button>
        </div>
      )}

      {status && (
        <div className="mb-3 flex flex-wrap items-center gap-2 text-sm">
          <span>{t('users.colStatus')} · {status === 'online' ? t('dashboard.online') : t(`users.status.${status}`)}</span>
          <Button size="sm" variant="secondary" onClick={() => {
            setPage(0)
            navigate({ to: '/users', search: {}, replace: true })
          }}>{t('users.clearStatus')}</Button>
        </div>
      )}
      {(online.data?.partial || (online.isError && status !== 'online')) &&
        <p role="status" className="mb-3 text-sm text-muted-foreground">{t('dashboard.partialOnline')}</p>}
      {toggle.isError && <p role="alert" className="text-sm text-destructive">{t('common.error')}</p>}
      <Card className="p-0">
        {users.isPending ? (
          <p className="p-6 text-sm text-muted-foreground">{t('common.loading')}</p>
        ) : users.isError ? (
          <div className="p-6 text-sm">
            <p className="text-destructive">{t('common.error')}</p>
            <Button variant="secondary" size="sm" className="mt-3" onClick={() => users.refetch()}>
              {t('common.retry')}
            </Button>
          </div>
        ) : users.data.all === 0 ? (
          <EmptyState icon={<UserPlus className="h-6 w-6" />} title={t('users.emptyTitle')} text={t('users.emptyText')} action={addButton} />
        ) : (
          <>
            <div className="flex flex-wrap items-center justify-between gap-3 border-b p-4">
              <div className="relative min-w-0 flex-1 basis-52 max-w-sm">
                <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
                <Input aria-label={t('users.search')} value={query} maxLength={500} onChange={(e) => setQuery(e.target.value)} placeholder={t('users.search')} className="pl-9" />
              </div>
              {!!groups.data?.length && <Select className="max-w-full sm:w-56" aria-label={t('accessGroups.title')} value={activeGroup}
                onChange={e => { setGroupFilter(e.target.value); setPage(0) }}>
                <option value="">{t('accessGroups.allUsers')}</option>
                <option value="none">{t('accessGroups.ungrouped')}</option>
                {groups.data.map(g => <option key={g.id} value={g.id}>{g.name}</option>)}
              </Select>}
              {!waitingForOnline && !(status === 'online' && unknownOnline) && <span className="text-xs text-muted-foreground">{t('users.count', { count: total })}</span>}
            </div>
            {users.isPlaceholderData || term !== query.trim() ? (
              <p role="status" className="p-6 text-sm text-muted-foreground">{t('common.loading')}</p>
            ) : waitingForOnline ? (
              <div className="p-6"><QueryNotice query={online} /></div>
            ) : total === 0 ? (
              <p className="p-6 text-sm text-muted-foreground">{t(status === 'online' && unknownOnline ? 'dashboard.onlineUnknown' : 'users.nothingFound')}</p>
            ) : (
              <div className="overflow-x-auto">
                <table className="w-full text-sm">
                  <thead>
                    <tr className="text-left text-xs text-muted-foreground">
                      <th className="px-5 py-3 font-normal">{t('users.colName')}</th>
                      <th className="px-5 py-3 font-normal">{t('users.colStatus')}</th>
                      <th className="px-5 py-3 font-normal">{t('users.colTraffic')}</th>
                      <th className="px-5 py-3 font-normal">{t('users.colSpeed')}</th>
                      <th className="px-5 py-3 font-normal">{t('users.colExpire')}</th>
                      <th className="px-5 py-3" />
                    </tr>
                  </thead>
                  <tbody>
                    {shown.map((u) => {
                      const left = u.expireAt ? (new Date(u.expireAt).getTime() - Date.now()) / 86_400_000 : null
                      return (
                        <tr
                          key={u.id}
                          className="cursor-pointer border-t transition hover:bg-muted/50 focus-within:bg-muted/50"
                          onClick={(event) => {
                            const target = event.target
                            // RowMenu renders in a portal. Its events also bubble through this row.
                            if (!(target instanceof Element) || !event.currentTarget.contains(target)) return
                            if (target.closest('button, a, [data-actions]') || window.getSelection()?.toString()) return
                            openDetails(u.id)
                          }}
                        >
                          <td className="px-5 py-3">
                            <button type="button" className="flex items-center gap-2 text-left font-medium underline-offset-4 hover:underline" aria-haspopup="dialog" onClick={() => openDetails(u.id)}>
                              <OnlineDot entry={onlineBy.get(u.id)} unknown={unknownOnline} />
                              {u.name}
                            </button>
                            {!!u.groupIds?.length && <div className="max-w-60 truncate pl-4 text-xs text-muted-foreground"
                              title={u.groupIds.map(id => groupNames.get(id) ?? '#' + id).join(', ')}>
                              {groupNames.get(u.groupIds[0]) ?? '#' + u.groupIds[0]}{u.groupIds.length > 1 && ' +' + (u.groupIds.length - 1)}
                            </div>}
                            {u.note && <div className="pl-4 text-xs text-muted-foreground">{u.note}</div>}
                          </td>
                          <td className="px-5 py-3">
                            <Badge tone={statusTone[u.status]}>
                              <StatusIcon status={u.status} />
                              {t(`users.status.${u.status}`)}
                            </Badge>
                          </td>
                          <td className="px-5 py-3">
                            <div className="flex items-center gap-2.5 whitespace-nowrap">
                              <UsageRing part={u.trafficLimit ? u.trafficUsed / u.trafficLimit : null} />
                              <div className="leading-tight">
                                <div>{formatBytes(u.trafficUsed, lng)}</div>
                                <div className="text-xs text-muted-foreground">
                                  {u.trafficLimit ? t('users.ofLimit', { limit: formatBytes(u.trafficLimit, lng) }) : t('common.unlimited')}
                                </div>
                              </div>
                            </div>
                          </td>
                          <td className="px-5 py-3">
                            {onlineBy.has(u.id) ? (
                              <div className="whitespace-nowrap text-xs tabular-nums">
                                <div>↓ {formatBitrate(onlineBy.get(u.id)!.downBps, lng)}</div>
                                <div className="mt-0.5 text-muted-foreground">↑ {formatBitrate(onlineBy.get(u.id)!.upBps, lng)}</div>
                              </div>
                            ) : <span className="text-muted-foreground">—</span>}
                          </td>
                          <td className={cn('px-5 py-3 whitespace-nowrap', left === null ? 'text-muted-foreground' : left < 0 ? 'text-destructive' : left <= 3 ? 'text-warning' : 'text-muted-foreground')}>
                            {u.expireAt ? formatDate(u.expireAt, lng) : t('common.never')}
                          </td>
                          <td data-actions className="cursor-auto px-5 py-3">
                            <div className="flex items-center justify-end gap-1">
                              <Button variant="ghost" size="icon" aria-label={t('users.connect')} title={t('users.connect')} onClick={() => setConnecting(u)}>
                                <QrCode className="h-4 w-4" />
                              </Button>
                              <RowMenu
                                label={t('users.more')}
                                items={[
                                  { label: t('common.edit'), icon: <Pencil className="h-4 w-4" />, onClick: () => setEditing(u) },
                                  {
                                    label: u.enabled ? t('users.disable') : t('users.enable'),
                                    icon: <Power className="h-4 w-4" />,
                                    disabled: toggle.isPending,
                                    onClick: () => toggle.mutate(u),
                                  },
                                  { label: t('common.delete'), icon: <Trash2 className="h-4 w-4" />, danger: true, onClick: () => { remove.reset(); setDeleting(u) } },
                                ]}
                              />
                            </div>
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
                {pages > 1 && (
                  <div className="flex items-center justify-between gap-3 border-t px-5 py-3 text-xs text-muted-foreground">
                    <span>{t('users.shown', { from: page * pageSize + 1, to: Math.min((page + 1) * pageSize, total), total })}</span>
                    <div className="flex items-center gap-1">
                      <Button variant="ghost" size="icon" aria-label={t('users.prev')} disabled={page === 0} onClick={() => setPage(page - 1)}>
                        <ChevronLeft className="h-4 w-4" />
                      </Button>
                      <span className="tabular-nums">
                        {page + 1} / {pages}
                      </span>
                      <Button variant="ghost" size="icon" aria-label={t('users.next')} disabled={page >= pages - 1} onClick={() => setPage(page + 1)}>
                        <ChevronRight className="h-4 w-4" />
                      </Button>
                    </div>
                  </div>
                )}
              </div>
            )}
          </>
        )}
      </Card>

      {editing && <UserDialog user={editing === 'new' ? null : editing} onClose={() => setEditing(null)} onSaved={invalidate} />}
      {connecting && <ConnectDialog user={connecting} onClose={() => setConnecting(null)} />}
      {details && !editing && (
        <UserDetails
          key={details.id}
          user={details}
          online={onlineBy.get(details.id)}
          unknownOnline={unknownOnline}
          onClose={closeDetails}
          onEdit={() => {
            setEditing(details)
            closeDetails()
          }}
        />
      )}

      <Dialog
        open={deleting !== null}
        busy={remove.isPending}
        onClose={() => setDeleting(null)}
        title={t('users.deleteTitle', { name: deleting?.name ?? '' })}
        description={t('users.deleteText')}
      >
        {remove.isError && <p role="alert" className="mb-3 text-sm text-destructive">{t('common.error')}</p>}
        <div className="flex justify-end gap-2">
          <Button variant="secondary" disabled={remove.isPending} onClick={() => setDeleting(null)}>
            {t('common.cancel')}
          </Button>
          <Button variant="danger" disabled={remove.isPending} onClick={() => deleting && remove.mutate(deleting)}>
            {t('common.delete')}
          </Button>
        </div>
      </Dialog>
    </>
  )
}

type PreviewFormat = 'links' | 'singbox' | 'mihomo'

function exclusion(row: SubscriptionPreviewRow, format: PreviewFormat) {
  if (row.reason) return row.reason
  if (row.transport === 'xhttp') return 'xhttp'
  if (format === 'singbox' && ['tuic', 'anytls', 'hysteria2'].includes(row.protocol)) return 'cert'
  return 'unsupported'
}

function SubscriptionPreview({ rows }: { rows: SubscriptionPreviewRow[] }) {
  const { t } = useTranslation()
  const kindLabel = useKindLabel()
  const [choice, setChoice] = useState<PreviewFormat | 'legacy'>('links')
  const legacy = choice === 'legacy'
  const format = choice === 'legacy' ? 'singbox' : choice
  const included = (row: SubscriptionPreviewRow) => row[format] && !(legacy && row.legacyReality === 'filtered')
  const count = rows.filter(included).length
  return (
    <div>
      <Select className="mt-3" aria-label={t('connect.previewFormat')} value={choice}
        onChange={event => setChoice(event.target.value as typeof choice)}>
        <option value="links">{t('connect.listFormat')}</option>
        <option value="singbox">sing-box · JSON</option>
        <option value="legacy">sing-box 1.14.4 · JSON</option>
        <option value="mihomo">Mihomo · Clash</option>
      </Select>
      <p className="mt-3 text-xs text-muted-foreground" role="status">
        {count ? t('connect.included', { count, total: rows.length }) : t('connect.emptyFormat')}
      </p>
      <ul className="mt-2 max-h-60 divide-y overflow-auto">
        {rows.map(row => (
          <li key={row.inboundId} className="flex items-start gap-2 py-2 text-sm">
            {included(row) ? <CircleCheck className="mt-0.5 h-4 w-4 shrink-0 text-success" aria-hidden /> :
              <Ban className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" aria-hidden />}
            <div className="min-w-0 wrap-anywhere">
              <div>{row.remark || '#' + row.inboundId}</div>
              <div className="text-xs text-muted-foreground">
                {kindLabel(row.protocol, row.transport)}
                {legacy && row.legacyReality && ' · ' + t(`connect.compatibility.${row.legacyReality}`)}
                {!row[format] && ' · ' + t(`connect.excluded.${exclusion(row, format)}`)}
              </div>
            </div>
          </li>
        ))}
      </ul>
    </div>
  )
}

type ConnectView = 'subscription' | 'individual' | 'files' | 'preview'

function ConnectDialog({ user, onClose }: { user: User; onClose: () => void }) {
  const { t } = useTranslation()
  const kindLabel = useKindLabel()
  const links = useQuery({ queryKey: ['users', user.id, 'links'], gcTime: 0, queryFn: () => api.users.links(user.id) })
  const status = links.data?.status ?? user.status
  const [picked, setPicked] = useState<ConnectView>('subscription')
  const [format, setFormat] = useState('auto')
  const views: ConnectView[] = []
  const connections = links.data?.links ?? []
  if (connections.some(l => l.protocol !== 'wireguard' && l.inSub)) views.push('subscription')
  if (connections.some(l => l.protocol !== 'wireguard') || !connections.length) views.push('individual')
  if (connections.some(l => l.wireguard) || user.amneziaKey) views.push('files')
  if (links.data?.preview?.length) views.push('preview')
  const view = views.includes(picked) ? picked : views[0]
  return (
    <Dialog open onClose={onClose} title={t('connect.title', { name: user.name })}>
      {links.isPending ? (
        <p className="text-sm text-muted-foreground">{t('common.loading')}</p>
      ) : links.isError ? (
        <div role="alert" className="flex flex-wrap items-center justify-between gap-2 text-sm text-destructive">
          {t('common.error')}
          <Button size="sm" variant="secondary" disabled={links.isFetching} onClick={() => links.refetch()}>{t('common.retry')}</Button>
        </div>
      ) : (
        <div className="max-h-[70vh] space-y-4 overflow-y-auto pr-1">
          {status !== 'active' && status !== 'throttled' && (
            <p className="rounded-xl bg-warning-soft px-3.5 py-2.5 text-sm text-warning">{t('connect.disabledUser')}</p>
          )}
          {views.length > 1 && <Tabs tabs={views} value={view} onChange={setPicked} label={v => t('connect.views.' + v)} />}
          {view === 'preview' && links.data.preview && <SubscriptionPreview rows={links.data.preview} />}
          {view === 'files' && links.data.links.map((l) => l.wireguard && (
            <WireGuardRow key={l.inboundId} name={l.remark} id={l.inboundId} profile={l.wireguard} />
          ))}
          {view === 'subscription' && (() => {
            // Which methods each subscription carries, named the way the admin named them.
            const matching = (family: 'xray' | 'singbox' | 'mihomo') => {
              const format = family === 'xray' ? 'links' : family
              if (links.data.preview) return links.data.preview.filter(row => row[format]).map(row => row.remark)
              return links.data.links
                .filter((l) => l.inSub && l.apps.includes(family) && (family !== 'xray' || l.url))
                .map((l) => l.remark)
            }
            const names = (family: 'xray' | 'singbox' | 'mihomo') => matching(family).join(', ')
            return (
              <div className="space-y-2">
                <div className="text-sm font-medium">{t('connect.subscriptions')}</div>
                <p className="-mt-1 text-xs text-muted-foreground">{t('connect.subscriptionsHint')}</p>
                {links.data.overLan && <p className="rounded-xl bg-accent px-3.5 py-2.5 text-xs text-accent-foreground">{t('connect.overLan')}</p>}
                <Select aria-label={t('connect.previewFormat')} value={format} onChange={e => setFormat(e.target.value)}>
                  <option value="auto">{t('connect.subAny')}</option>
                  <option value="xray">{t('connect.subXray')}</option>
                  <option value="singbox">{t('connect.subSingbox')}</option>
                  <option value="mihomo">{t('connect.subClash')}</option>
                </Select>
                {format === 'auto' ? <ShareRow label={t('connect.subAny')} hint={t('connect.subAnyHint')} text={links.data.subscriptionUrl} />
                  : !matching(format as 'xray' | 'singbox' | 'mihomo').length ? <p role="status" className="text-sm text-muted-foreground">{t('connect.emptyFormat')}</p>
                  : format === 'xray' ? <ShareRow label={t('connect.subXray')} hint={t('connect.subXrayHint', { list: names('xray') })} text={links.data.xrayUrl} />
                  : format === 'singbox' ? <ShareRow label={t('connect.subSingbox')} hint={t('connect.subSingboxHint', { list: names('singbox') })} text={links.data.singboxUrl} />
                  : <ShareRow label={t('connect.subClash')} hint={t('connect.subClashHint', { list: names('mihomo') })} text={links.data.clashUrl} />}
              </div>
            )
          })()}
          {view === 'individual' && <div>
            <p className="mb-2 mt-1 text-xs text-muted-foreground">{t('connect.linksHint')}</p>
            {links.data.links.length === 0 ? (
              <p className="text-sm text-muted-foreground">{t('connect.noLinks')}</p>
            ) : (
              <div className="space-y-2">
                {links.data.links.filter((l) => l.protocol !== 'wireguard').map((l) => {
                  // The remark defaults to the kind; show the kind only when the
                  // admin named the inbound something else entirely.
                  const kind = kindLabel(l.protocol, l.transport)
                  const named = l.remark.toLowerCase().includes(t(`inbounds.protocols.${l.protocol}.title`).split(' ')[0].toLowerCase())
                  const label = named ? l.remark : `${l.remark} · ${kind}`
                  const works =
                    t('connect.worksIn', { apps: l.apps.map((a) => t(`inbounds.apps.${a}`)).join(', ') }) +
                    (l.inSub ? '' : ` · ${t('connect.notInSub')}`)
                  if (l.inSub && (l.protocol === 'masque' || l.protocol === 'masque-h2')) {
                    return <div key={l.inboundId} className="space-y-2">
                      <ShareRow label={label} hint={works} text={l.url} />
                      <ShareRow label="MASQUE · Xray JSON" hint={t('connect.masqueJson')} text={`${links.data.subscriptionUrl}?format=masque&id=${l.inboundId}`} />
                    </div>
                  }
                  return l.url ? (
                    <ShareRow key={l.inboundId} label={label} hint={works} text={l.url} />
                  ) : (
                    <div key={l.inboundId} className="rounded-xl border border-dashed p-3.5">
                      <div className="text-sm font-medium">{label}</div>
                      <p className="mt-1 text-xs text-muted-foreground">{t('connect.onlySingbox')}</p>
                    </div>
                  )
                })}
              </div>
            )}
          </div>}
          {view === 'files' && user.amneziaKey && (
            <div>
              <div className="text-sm font-medium">Amnezia</div>
              <p className="mb-2 text-xs text-muted-foreground">{t('connect.amneziaHint')}</p>
              <ShareRow label={t('connect.amneziaKey')} text={user.amneziaKey} />
            </div>
          )}
          <div className="flex justify-end">
            <Button variant="secondary" onClick={onClose}>
              {t('common.close')}
            </Button>
          </div>
        </div>
      )}
    </Dialog>
  )
}

function useUserDirectory(enabled: boolean) {
  return useQuery({ queryKey: ['users', 'directory'], queryFn: api.users.directory, enabled, gcTime: 0 })
}

function useUserRecord(id?: number) {
  return useQuery({
    queryKey: ['users', 'record', id],
    queryFn: ({ signal }) => api.users.get(id!, signal),
    enabled: !!id, retry: false, gcTime: 0,
  })
}

function UserDialog({ user, onClose, onSaved }: { user: User | null; onClose: () => void; onSaved: () => void }) {
  const { t } = useTranslation()
  const [name, setName] = useState(user?.name ?? '')
  const [note, setNote] = useState(user?.note ?? '')
  const [limitGb, setLimitGb] = useState(() => {
    const gb = (user?.trafficLimit ?? 0) / GiB
    return gb > 0 && gb < 0.000001 ? gb.toFixed(12) : String(gb)
  })
  const quotaText = limitGb.trim().replace(',', '.')
  const quotaGb = Number(quotaText)
  const [speedLimit, setSpeedLimit] = useState(String(user?.speedLimitMbps ?? 0))
  const [quotaAction, setQuotaAction] = useState<QuotaAction>(user?.quotaAction ?? 'block')
  const [throttledSpeed, setThrottledSpeed] = useState(String(user?.throttledSpeedMbps ?? 5))
  const [resetPeriod, setResetPeriod] = useState<ResetPeriod>(user?.resetPeriod ?? 'none')
  const [expire, setExpire] = useState(toDateInput(user?.expireAt ?? null))
  const [enabled, setEnabled] = useState(user?.enabled ?? true)
  const [amneziaKey, setAmneziaKey] = useState(user?.amneziaKey ?? '')
  const [mode, setMode] = useState<'single' | 'batch'>('single')
  const bulk = mode === 'batch'
  const [naming, setNaming] = useState(initialNaming)
  const names = useMemo(() => batchNames(naming), [naming])
  const directory = useUserDirectory(bulk)
  const issue = useMemo(() => bulk && nameIssue(names, directory.data?.map(u => u.name) ?? []), [bulk, names, directory.data])
  const [policy, setPolicy] = useState({
    groupIds: user?.groupIds ?? [],
    deniedInboundIds: user?.deniedInboundIds ?? [],
    subHidden: user?.subHidden ?? [],
  })
  const groups = useQuery({ queryKey: ['access-groups'], queryFn: access.groups })
  const [created, setCreated] = useState<CreatedUser[] | null>(null)
  const record = useUserRecord(user?.id)
  const latest = record.data
  const checking = (bulk && !directory.isSuccess) || (!!user && !record.isSuccess)
  const stale = !!user && !!latest && (['groupIds', 'deniedInboundIds', 'subHidden'] as const)
    .some(field => (user[field] ?? []).join(',') !== (latest[field] ?? []).join(','))
  const inbounds = useQuery({ queryKey: ['inbounds'], queryFn: api.inbounds.list })
  const [errors, setErrors] = useState<Record<string, string>>({})

  const save = useMutation({
    gcTime: 0,
    mutationFn: async (input: UserInput) => {
      if (bulk) return access.createUsers(names, input)
      if (user) await api.users.update(user.id, input)
      else await api.users.create(input)
      return null
    },
    onSuccess: result => {
      onSaved()
      if (result) setCreated(result)
      else onClose()
    },
    onError: (err) => {
      if (err instanceof ApiError && err.status === 409) setErrors({ form: t('users.nameTaken') })
      else if (err instanceof ApiError) setErrors({ form: err.message })
      else setErrors({ form: t('common.error') })
    },
  })

  function submit(e: FormEvent) {
    e.preventDefault()
    setErrors({})
    if (checking || stale || issue || save.isPending || !groups.isSuccess || !inbounds.isSuccess) return
    const trafficLimit = Math.round(quotaGb * GiB)
    if (!/^(?:\d+(?:\.\d*)?|\.\d+)$/.test(quotaText) || !Number.isSafeInteger(trafficLimit) || (trafficLimit === 0 && /[1-9]/.test(quotaText))) {
      setErrors({ trafficLimit: t('users.invalidLimit') })
      return
    }
    const expireAt = user && expire === toDateInput(user.expireAt) ? user.expireAt : fromDateInput(expire)
    save.mutate({
      name: bulk ? '' : name, note, enabled, resetPeriod, trafficLimit, speedLimitMbps: Number(speedLimit),
      quotaAction: trafficLimit ? quotaAction : 'block', throttledSpeedMbps: Number(throttledSpeed),
      expireAt, amneziaKey: bulk ? '' : amneziaKey, ...policy,
    })
  }

  if (created) return <BatchResult created={created} onClose={onClose} />

  return (
    <Dialog open busy={save.isPending} onClose={onClose} title={user ? t('users.editTitle', { name: user.name }) : t('users.createTitle')}>
      <form onSubmit={submit}>
        <fieldset disabled={save.isPending} className="min-w-0 space-y-4">
          {!user && <Tabs tabs={['single', 'batch'] as const} value={mode} label={m => t('batch.' + m)}
            onChange={m => { setMode(m); setErrors({}) }} />}
          {bulk ? <BatchNames value={naming} change={setNaming} names={names} error={issue ? t('batch.' + issue.error, { name: issue.name }) : undefined} /> :
          <Field label={t('users.name')} hint={t('users.nameHint')} error={errors.name}>
            {(id) => <Input id={id} value={name} onChange={(e) => setName(e.target.value)} maxLength={64} autoFocus required />}
          </Field>}
          <Field label={t('users.note')} error={errors.note}>
            {(id) => <Input id={id} value={note} onChange={(e) => setNote(e.target.value)} placeholder={t('users.notePlaceholder')} maxLength={500} />}
          </Field>
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label={t('users.trafficLimit')} hint={t('users.trafficLimitHint')} error={errors.trafficLimit}>
              {(id) => <Input id={id} inputMode="decimal" value={limitGb} onChange={(e) => setLimitGb(e.target.value)} />}
            </Field>
            <Field label={t('users.resetPeriod')} error={errors.resetPeriod}>
              {(id) => (
                <Select id={id} value={resetPeriod} onChange={(e) => setResetPeriod(e.target.value as ResetPeriod)}>
                  {resetPeriods.map((p) => (
                    <option key={p} value={p}>
                      {t(`users.reset.${p}`)}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
          </div>
          <section className="overflow-hidden rounded-xl border bg-muted/20">
            <div className="flex items-center gap-2 border-b px-4 py-3 text-sm font-medium">
              <Gauge className="h-4 w-4 text-muted-foreground" />
              {t('users.speedTitle')}
            </div>
            <div className="divide-y px-4">
              {quotaGb > 0 && (
                <Field className="grid grid-cols-1 sm:grid-cols-[minmax(0,1fr)_190px] items-center gap-3 py-3" label={t('users.quotaAction')} error={errors.quotaAction}>
                  {(id) => (
                    <Select id={id} value={quotaAction} onChange={(e) => setQuotaAction(e.target.value as QuotaAction)}>
                      <option value="block">{t('users.quotaBlock')}</option>
                      <option value="throttle">{t('users.quotaThrottle')}</option>
                    </Select>
                  )}
                </Field>
              )}
              {quotaGb > 0 && quotaAction === 'throttle' && (
                <Field className="grid grid-cols-1 sm:grid-cols-[minmax(0,1fr)_180px] items-center gap-3 py-3 [&>p]:sm:col-start-2" label={t('users.throttledSpeed')} error={errors.throttledSpeedMbps}>
                  {(id) => <Input id={id} type="number" min="1" step="1" value={throttledSpeed} onChange={(e) => setThrottledSpeed(e.target.value)} required />}
                </Field>
              )}
              <Field className="grid grid-cols-1 sm:grid-cols-[minmax(0,1fr)_180px] items-center gap-3 py-3 [&>p]:sm:col-start-2" label={t('users.speedLimit')} error={errors.speedLimitMbps}>
                {(id) => <Input id={id} type="number" min="0" max="1000000" step="1" required value={speedLimit} onChange={(e) => setSpeedLimit(e.target.value)} />}
              </Field>
            </div>
            <p className="border-t px-4 py-3 text-xs leading-relaxed text-muted-foreground">{t('users.speedCardHint')}</p>
          </section>
          <Field label={t('users.expireAt')} hint={t('users.expireAtHint')} error={errors.expireAt}>
            {(id) => <Input id={id} type="date" value={expire} onChange={(e) => setExpire(e.target.value)} />}
          </Field>
          {inbounds.isPending && <p role="status" className="text-sm">{t('users.inSub')} · {t('common.loading')}</p>}
          {inbounds.isError && (
            <div role="alert" className="flex flex-wrap items-center justify-between gap-2 text-sm text-destructive">
              {t('users.inboundsError')}
              <Button type="button" size="sm" variant="secondary" disabled={inbounds.isFetching} onClick={() => inbounds.refetch()}>{t('common.retry')}</Button>
            </div>
          )}
          {groups.isError && <p role="alert" className="text-sm text-destructive">
            {t('accessGroups.unavailable')} <Button size="sm" variant="secondary" onClick={() => groups.refetch()}>{t('common.retry')}</Button>
          </p>}
          {groups.isPending && <p role="status" className="text-sm">{t('accessGroups.title')} · {t('common.loading')}</p>}
          {groups.data && inbounds.data && <AccessFields groups={groups.data} inbounds={inbounds.data}
            previouslyGrouped={!!user?.groupIds?.length} value={policy} change={setPolicy} />}
          {!bulk && <Field label={t('users.amneziaKey')} hint={t('users.amneziaKeyHint')} error={errors.amneziaKey}>
            {(id) => (
              <textarea
                id={id}
                rows={2}
                value={amneziaKey}
                onChange={(e) => setAmneziaKey(e.target.value)}
                placeholder="vpn://…"
                spellCheck={false}
                className="w-full rounded-xl border border-input bg-card px-3.5 py-2.5 font-mono text-xs outline-none focus-visible:ring-2 focus-visible:ring-ring"
              />
            )}
          </Field>}
          <div className="flex items-start justify-between gap-4 rounded-xl bg-muted/60 p-3.5">
            <div>
              <div className="text-sm font-medium">{t('users.enabled')}</div>
              <div className="text-xs text-muted-foreground">{t('users.enabledHint')}</div>
            </div>
            <Switch checked={enabled} onChange={setEnabled} label={t('users.enabled')} />
          </div>
          {bulk && !directory.isSuccess && <QueryNotice query={directory} />}
          {user && !record.isSuccess && <QueryNotice query={record} />}
          {stale && <p role="alert" className="text-sm text-destructive">{t('accessGroups.changed')}</p>}
          {errors.form && <p role="alert" className="text-sm text-destructive wrap-anywhere">{errors.form}</p>}
          <div className="flex justify-end gap-2 pt-2">
            <Button type="button" variant="secondary" onClick={onClose}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" disabled={save.isPending || checking || stale || !!issue || !groups.isSuccess || !inbounds.isSuccess}>
              {bulk ? t('batch.create', { count: names.length }) : t('common.save')}
            </Button>
          </div>
        </fieldset>
      </form>
    </Dialog>
  )
}

function OnlineDot({ entry, unknown }: { entry?: OnlineEntry; unknown: boolean }) {
  const { t } = useTranslation()
  const label = entry ? t('users.onlineNow', { ips: entry.ips.join(', ') || '—' }) : t(unknown ? 'dashboard.onlineUnknown' : 'users.offline')
  return (
    <span
      role="img"
      aria-label={label}
      title={label}
      className={cn('h-2 w-2 shrink-0 rounded-full', entry ? 'bg-success' : unknown ? 'bg-warning' : 'border border-muted-foreground/50')}
    />
  )
}

function QueryNotice({ query }: { query: { isError: boolean; isFetching: boolean; refetch: () => unknown } }) {
  const { t } = useTranslation()
  if (!query.isError) return <p role="status" className="text-sm text-muted-foreground">{t('common.loading')}</p>
  return (
    <div role="alert" className="flex flex-wrap items-center gap-2 text-sm text-destructive">
      {t('common.error')}
      <Button variant="secondary" size="sm" disabled={query.isFetching} onClick={() => query.refetch()}>{t('common.retry')}</Button>
    </div>
  )
}

function UserDetails({ user, online, unknownOnline, onClose, onEdit }: { user: User; online?: OnlineEntry; unknownOnline: boolean; onClose: () => void; onEdit: () => void }) {
  const { t, i18n } = useTranslation()
  const lng = i18n.language
  const qc = useQueryClient()
  const traffic = useQuery({ queryKey: ['traffic', 30, user.id], queryFn: () => api.users.traffic(user.id, 30), refetchInterval: 60_000 })
  const trafficSettings = useQuery({ queryKey: ['settings', 'traffic'], queryFn: api.settings.traffic })
  const [graph, setGraph] = useState<'minute' | 'day'>('minute')
  const [selectedDay, setSelectedDay] = useState<string | null>(null)
  // Daily totals include today in the server's time zone.
  const serverDay = traffic.data?.at(-1)?.day
  const historyExpired = !!selectedDay && !!serverDay && !canSelect(selectedDay, traffic.data)
  const detailed = trafficSettings.isSuccess && trafficSettings.data.detailed
  const minuteTraffic = useQuery({
    queryKey: ['traffic-minutes', user.id, selectedDay ?? 'latest'],
    queryFn: () => api.users.trafficMinutes(user.id, selectedDay ?? undefined),
    enabled: graph === 'minute' && detailed && !historyExpired,
    refetchInterval: minuteRefresh(selectedDay, serverDay),
  })
  const [confirmReset, setConfirmReset] = useState(false)
  const done = () => {
    qc.invalidateQueries({ queryKey: ['users'] })
    qc.invalidateQueries({ queryKey: ['traffic'] })
    qc.invalidateQueries({ queryKey: ['traffic-minutes'] })
  }
  const extend = useMutation({ mutationFn: () => api.users.extend(user.id, 30), onSuccess: done })
  const reset = useMutation({
    mutationFn: () => api.users.resetTraffic(user.id),
    onSuccess: () => {
      setConfirmReset(false)
      done()
    },
  })
  const busy = extend.isPending || reset.isPending
  const expired = user.expireAt !== null && new Date(user.expireAt) < new Date()

  return (
    <Dialog open busy={busy} onClose={onClose} title={user.name} description={user.note || undefined}>
      <div className="max-h-[75vh] space-y-5 overflow-y-auto pr-1">
        <div className="grid grid-cols-2 gap-3 text-sm sm:grid-cols-3">
          <div className="rounded-xl bg-muted/60 p-3">
            <div className="text-xs text-muted-foreground">{t('users.colStatus')}</div>
            <div className="mt-1">
              <Badge tone={statusTone[user.status]}>{t(`users.status.${user.status}`)}</Badge>
            </div>
          </div>
          <div className="rounded-xl bg-muted/60 p-3">
            <div className="text-xs text-muted-foreground">{t('users.colTraffic')}</div>
            <div className="mt-1 font-medium whitespace-nowrap">
              {formatBytes(user.trafficUsed, lng)}
              <span className="font-normal text-muted-foreground"> / {user.trafficLimit ? formatBytes(user.trafficLimit, lng) : '∞'}</span>
            </div>
            {user.resetPeriod !== 'none' && <div className="text-xs text-muted-foreground">{t(`users.reset.${user.resetPeriod}`)}</div>}
          </div>
          <div className="col-span-2 rounded-xl bg-muted/60 p-3 sm:col-span-1">
            <div className="text-xs text-muted-foreground">{t('users.colExpire')}</div>
            <div className={expired ? 'mt-1 font-medium text-warning' : 'mt-1 font-medium'}>
              {user.expireAt ? formatDate(user.expireAt, lng) : t('common.never')}
            </div>
          </div>
        </div>

        <div className="rounded-lg border p-3.5 text-sm">
          <div className="flex items-center gap-2 font-medium">
            <OnlineDot entry={online} unknown={unknownOnline} />
            {online ? t('users.online') : t(unknownOnline ? 'dashboard.onlineUnknown' : 'users.offline')}
          </div>
          <p className="mt-1 text-xs text-muted-foreground">
            {online ? t('users.onlineIps', { ips: online.ips.join(', ') || '—' }) : t(unknownOnline ? 'dashboard.partialOnline' : 'users.offlineHint')}
          </p>
          {online && (
            <div className="mt-2 flex gap-4 text-xs tabular-nums">
              <span>↓ {formatBitrate(online.downBps, lng)}</span>
              <span>↑ {formatBitrate(online.upBps, lng)}</span>
            </div>
          )}
        </div>

        <SubFetches userId={user.id} />

        <div>
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex items-center gap-2 text-sm font-medium">
              {graph === 'minute' && selectedDay ? new Date(`${selectedDay}T00:00:00`).toLocaleDateString(lng, { day: 'numeric', month: 'long', year: 'numeric' }) : t(graph === 'minute' ? 'users.traffic24' : 'users.traffic30')}
              {graph === 'minute' && selectedDay && (
                <button type="button" className="text-xs font-normal text-muted-foreground underline-offset-4 hover:text-foreground hover:underline" onClick={() => setSelectedDay(null)}>
                  {t('users.latest24')}
                </button>
              )}
            </div>
            <div className="flex rounded-lg bg-muted p-0.5 text-xs">
              {(['minute', 'day'] as const).map((mode) => (
                <button key={mode} type="button" aria-pressed={graph === mode} onClick={() => setGraph(mode)} className={cn('rounded-md px-2.5 py-1.5 transition', graph === mode ? 'bg-card font-medium shadow-sm' : 'text-muted-foreground hover:text-foreground')}>
                  {t(mode === 'minute' ? 'users.byMinute' : 'users.byDay')}
                </button>
              ))}
            </div>
          </div>
          <div className="mt-2">
            {graph === 'day' ? (
              traffic.isSuccess ? (
                <>
                  {detailed && <p className="mb-3 text-xs text-muted-foreground">{t('chart.selectRecent')}</p>}
                  <TrafficChart
                    data={traffic.data}
                    height={150}
                    canSelect={(day) => canSelect(day, traffic.data)}
                    onSelect={detailed ? (day) => { setSelectedDay(day); setGraph('minute') } : undefined}
                  />
                </>
              ) : <QueryNotice query={traffic} />
            ) : !trafficSettings.isSuccess ? (
              <QueryNotice query={trafficSettings} />
            ) : !detailed ? (
              <p className="rounded-xl bg-muted/60 p-3.5 text-xs text-muted-foreground">{t('users.detailedOff')}</p>
            ) : historyExpired ? (
              <p className="rounded-xl bg-muted/60 p-3.5 text-xs text-muted-foreground">{t('users.historyExpired')}</p>
            ) : minuteTraffic.isSuccess && !minuteTraffic.data.length ? (
              <p className="text-sm text-muted-foreground">{t('chart.noSamples')}</p>
            ) : minuteTraffic.isSuccess ? (
              <MinuteTrafficChart key={selectedDay ?? 'latest'} day={selectedDay ?? undefined} data={minuteTraffic.data} height={180} />
            ) : <QueryNotice query={minuteTraffic} />}
          </div>
        </div>

        {confirmReset ? (
          <div className="rounded-xl bg-warning-soft p-3.5 text-sm">
            <p>{t('users.resetConfirm', { used: formatBytes(user.trafficUsed, lng) })}</p>
            <div className="mt-3 flex justify-end gap-2">
              <Button variant="secondary" size="sm" disabled={busy} onClick={() => { reset.reset(); setConfirmReset(false) }}>
                {t('common.cancel')}
              </Button>
              <Button variant="danger" size="sm" disabled={busy} onClick={() => reset.mutate()}>
                {t('users.resetTraffic')}
              </Button>
            </div>
          </div>
        ) : (
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap gap-2">
              <Button
                variant="secondary"
                size="sm"
                disabled={!user.expireAt || busy}
                title={user.expireAt ? undefined : t('users.extendNoExpiry')}
                onClick={() => extend.mutate()}
              >
                <CalendarPlus className="h-4 w-4" />
                {t('users.extend30')}
              </Button>
              <Button variant="secondary" size="sm" disabled={busy || user.trafficUsed === 0} onClick={() => setConfirmReset(true)}>
                <RotateCcw className="h-4 w-4" />
                {t('users.resetTraffic')}
              </Button>
            </div>
            <div className="flex gap-2">
              <Button variant="ghost" size="sm" disabled={busy} onClick={onEdit}>
                <Pencil className="h-4 w-4" />
                {t('common.edit')}
              </Button>
              <Button variant="secondary" size="sm" disabled={busy} onClick={onClose}>
                {t('common.close')}
              </Button>
            </div>
          </div>
        )}
        {(extend.isError || reset.isError) && <p role="alert" className="text-sm text-destructive">{t('common.error')}</p>}
      </div>
    </Dialog>
  )
}

// appName — название приложения из User-Agent: «v2RayTun/5.10», «Hiddify/2.5».
function appName(ua: string) {
  if (!ua) return '?'
  return ua.split(/[\s;(]/)[0].slice(0, 40)
}


function SubFetches({ userId }: { userId: number }) {
  const { t, i18n } = useTranslation()
  const qc = useQueryClient()
  const key = ['subscription-devices', userId]
  const devices = useQuery({ queryKey: key, queryFn: () => api.users.devices(userId), refetchInterval: 30_000 })
  const history = useQuery({ queryKey: ['sub-fetches', userId], queryFn: () => api.users.fetches(userId), refetchInterval: 30_000 })
  const [limit, setLimit] = useState<string | null>(null)
  const save = useMutation({
    mutationFn: (patch: { limit: number } | { id: number; trusted: boolean }) => api.users.updateDevices(userId, patch),
    onSuccess: (data, patch) => {
      qc.setQueryData(key, data)
      if ('limit' in patch) setLimit(null)
    },
  })
  const list = devices.data?.devices ?? []
  const max = devices.data?.limit ?? 0
  const stamp = (date: string) => new Date(date).toLocaleString(i18n.language, { dateStyle: 'short', timeStyle: 'short' })
  const valid = limit !== null && /^\d+$/.test(limit) && Number(limit) <= 64
  return (
    <section className="min-w-0 rounded-lg border p-3.5 text-sm">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="font-medium">{t('users.devices')}</h3>
        {devices.data && <Badge tone={max && list.length > max ? 'warning' : 'muted'}>{list.length}{max ? ' / ' + max : ''}</Badge>}
      </div>
      <p className="mt-1 text-xs text-muted-foreground">{t('users.devicesHint')}</p>
      {!devices.isSuccess ? <QueryNotice query={devices} /> : <>
        {max > 0 && list.length > max && <p className="mt-2 text-xs font-medium">{t('users.limitExceeded')}</p>}
        {list.length === 64 && <p className="mt-2 text-xs">{t('users.devicesFull')}</p>}
        <ul className="mt-2 max-h-64 divide-y overflow-auto">
          {list.map(d => (
            <li key={d.id} className="flex flex-wrap items-center justify-between gap-2 py-2">
              <div className="min-w-0 [overflow-wrap:anywhere]">
                <div className="font-medium">{[d.model, d.os, d.app].filter(Boolean).join(' · ') || t('users.unknownDevice')} <span className="text-xs text-muted-foreground">#{d.id}</span></div>
                {d.core && d.core !== d.app && <div className="text-xs">{d.core}</div>}
                {d.compatibility && <p className="mt-1 text-xs font-medium">{t(`connect.compatibility.${d.compatibility}`)}</p>}
                <div className="mt-1 text-xs text-muted-foreground">{t('users.firstSeen')} {stamp(d.firstSeen)} · {t('users.lastSeen')} {stamp(d.lastSeen)}</div>
              </div>
              <label className="inline-flex cursor-pointer items-center gap-2 text-xs">
                <input type="checkbox" className="accent-primary" checked={d.trusted} disabled={save.isPending}
                  onChange={e => save.mutate({ id: d.id, trusted: e.target.checked })} />
                {t('users.trusted')}
              </label>
            </li>
          ))}
        </ul>
        <div className="mt-2 flex flex-wrap items-center gap-2">
          <label className="inline-flex items-center gap-2 text-xs">
            {t('users.deviceLimit')}
            <Input type="number" min={0} max={64} className="w-20" value={limit ?? max} disabled={save.isPending} onChange={e => setLimit(e.target.value)} />
          </label>
          {limit !== null && <Button size="sm" disabled={!valid || save.isPending} onClick={() => save.mutate({ limit: Number(limit) })}>{t('common.save')}</Button>}
        </div>
        <p className="mt-1 text-xs text-muted-foreground">{t('users.limitHint')}</p>
        {save.isError && <p role="alert" className="mt-1 text-xs text-destructive">{t('common.error')}</p>}
      </>}
      <details className="mt-3 border-t pt-3">
        <summary className="cursor-pointer font-medium">{t('users.fetches')}{history.data && ' (' + history.data.length + ')'}</summary>
        {!history.isSuccess ? <QueryNotice query={history} /> : history.data.length === 0 ?
          <p className="mt-1 text-xs text-muted-foreground">{t('users.fetchesNone')}</p> :
          <ul className="mt-2 max-h-60 divide-y overflow-auto text-xs">
            {history.data.map((f, i) => (
              <li key={i} className="py-2 [overflow-wrap:anywhere]">
                <div>{[f.client.model, f.client.os, f.client.app || appName(f.app), f.client.core !== f.client.app && f.client.core].filter(Boolean).join(' · ')}</div>
                {f.client.compatibility && <p className="mt-1 font-medium">{t(`connect.compatibility.${f.client.compatibility}`)}</p>}
                <div className="mt-1 text-muted-foreground">{stamp(f.at)} · {f.ip} · {f.client.identified ? 'HWID' : t('users.noId')}</div>
              </li>
            ))}
          </ul>}
      </details>
    </section>
  )
}

// StatusIcon — значок к статусу пользователя в пилюле.
function StatusIcon({ status }: { status: UserStatus }) {
  const Icon = { active: CircleCheck, disabled: Ban, expired: Clock, limited: Gauge, throttled: Gauge }[status]
  return <Icon className="h-3.5 w-3.5" />
}
