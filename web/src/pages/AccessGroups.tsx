import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowLeft, ChevronRight, Download, Plus } from 'lucide-react'
import { Button, Dialog, Field, Input, Select, Tabs } from '@/components/ui'
import { api, ApiError, type Inbound, type User } from '@/lib/api'
import { access, type AccessGroup, type CreatedUser } from '@/lib/access'
import { subscriptionCSV, type Naming } from '@/lib/batch'
import { useKindLabel } from './InboundsPage'

function toggle(ids: number[], id: number) {
  return ids.includes(id) ? ids.filter(n => n !== id) : [...ids, id]
}

export function BatchNames({ value, change, names, error }: {
  value: Naming; change: (v: Naming) => void; names: string[]; error?: string
}) {
  const { t } = useTranslation()
  return (
    <div className="space-y-3">
      <Field label={t('batch.source')}>
        {id => <Select id={id} value={value.mode} onChange={e => change({ ...value, mode: e.target.value as Naming['mode'] })}>
          <option value="generate">{t('batch.generate')}</option>
          <option value="list">{t('batch.list')}</option>
        </Select>}
      </Field>
      {value.mode === 'generate' ? (
        <div className="grid grid-cols-2 gap-3">
          <Field label={t('batch.prefix')} className="col-span-2">
            {id => <Input id={id} maxLength={63} value={value.prefix} onChange={e => change({ ...value, prefix: e.target.value })} />}
          </Field>
          <Field label={t('batch.start')}>
            {id => <Input id={id} inputMode="numeric" pattern="[0-9]{1,9}" maxLength={9} required value={value.start} onChange={e => change({ ...value, start: e.target.value })} />}
          </Field>
          <Field label={t('batch.count')}>
            {id => <Input id={id} type="number" min={1} max={200} required value={value.count} onChange={e => change({ ...value, count: e.target.value })} />}
          </Field>
        </div>
      ) : (
        <Field label={t('batch.lines')} hint={t('users.nameHint')}>
          {id => <textarea id={id} value={value.list} rows={5} maxLength={27000} required spellCheck={false}
            className="w-full rounded-xl border border-input bg-card p-3 text-sm focus-visible:ring-2 focus-visible:ring-ring"
            onChange={e => change({ ...value, list: e.target.value })} />}
        </Field>
      )}
      {error ? <p role="alert" className="text-sm wrap-anywhere text-destructive">{error}</p> :
        <p className="text-sm wrap-anywhere text-muted-foreground" role="status">
          {names.length <= 4 ? names.join(', ') : names.slice(0, 3).join(', ') + ' … ' + names.at(-1)}
        </p>}
    </div>
  )
}

export function BatchResult({ created, onClose }: { created: CreatedUser[]; onClose: () => void }) {
  const { t } = useTranslation()
  function download() {
    const url = URL.createObjectURL(new Blob([subscriptionCSV(created)], { type: 'text/csv;charset=utf-8' }))
    const link = document.createElement('a')
    link.href = url
    link.download = 'subscriptions-' + new Date().toISOString().slice(0, 10) + '.csv'
    link.click()
    window.setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
  return (
    <Dialog open title={t('batch.created', { count: created.length })} description={t('batch.exportHint')} onClose={onClose}>
      <div className="mb-4 max-h-60 overflow-y-auto rounded-lg border p-3 text-sm wrap-anywhere">
        {created.map(u => <p key={u.id}>{u.name}</p>)}
      </div>
      <div className="flex flex-wrap justify-end gap-2">
        <Button variant="secondary" onClick={onClose}>{t('common.close')}</Button>
        <Button onClick={download}><Download className="size-4" />{t('batch.download')}</Button>
      </div>
    </Dialog>
  )
}

function InboundName({ inbound }: { inbound: Inbound }) {
  const { t } = useTranslation()
  const label = useKindLabel()
  return (
    <span className="min-w-0 text-sm wrap-anywhere">
      {inbound.remark}
      <span className="block text-xs text-muted-foreground">
        {label(inbound.protocol, inbound.transport)} · {inbound.port}{!inbound.enabled && ' · ' + t('users.inboundOff')}
      </span>
    </span>
  )
}

type Policy = { groupIds: number[]; deniedInboundIds: number[]; subHidden: number[] }
export function AccessFields({ value, change, inbounds, groups, previouslyGrouped }: {
  value: Policy; change: (v: Policy) => void; inbounds: Inbound[]; groups: AccessGroup[]; previouslyGrouped: boolean
}) {
  const { t } = useTranslation()
  const { groupIds, deniedInboundIds, subHidden } = value
  const allowed = new Set(groups.filter(g => groupIds.includes(g.id)).flatMap(g => g.inboundIds ?? []))
  const outside = (id: number) => !!groupIds.length && !allowed.has(id)
  const granted = inbounds.filter(i => !outside(i.id) && !deniedInboundIds.includes(i.id))
  return (
    <section className="space-y-2 text-sm">
      {groups.length > 0 && <>
        <h3 className="font-medium">{t('accessGroups.title')}</h3>
        <div className="max-h-44 divide-y overflow-y-auto rounded-lg border">
          {groups.map(g => <label key={g.id} className="flex items-center gap-2 px-3 py-2.5 wrap-anywhere">
            <input type="checkbox" className="size-4 shrink-0 accent-primary" checked={groupIds.includes(g.id)}
              disabled={groupIds.length >= 100 && !groupIds.includes(g.id)}
              onChange={() => change({ ...value, groupIds: toggle(groupIds, g.id) })} />
            {g.name}
          </label>)}
        </div>
        <p className="text-xs text-muted-foreground">{t(groupIds.length ? 'accessGroups.union' : 'accessGroups.noGroup')}</p>
        {previouslyGrouped && !groupIds.length && <p role="alert" className="text-xs text-warning">{t('accessGroups.last')}</p>}
      </>}
      {!!inbounds.length && <details className="rounded-lg border">
        <summary className="cursor-pointer p-3 font-medium">
          {t('accessGroups.connections', { n: granted.length, total: inbounds.length })}
        </summary>
        <p className="px-3 pb-3 text-xs text-muted-foreground">{t('accessGroups.overrideHint')}</p>
        <div className="max-h-64 divide-y overflow-y-auto border-t">
          {inbounds.map(ib => {
            const id = ib.id
            const denied = deniedInboundIds.includes(id)
            const file = ib.protocol === 'wireguard'
            const hidden = subHidden.includes(id)
            return <div key={id} className="grid items-center gap-2 p-3 sm:grid-cols-[minmax(0,1fr)_12rem]">
              <InboundName inbound={ib} />
              {outside(id) && !denied ? <span className="text-xs text-muted-foreground">{t('accessGroups.outside')}</span> :
                <Select aria-label={t('accessGroups.accessTo', { name: ib.remark })} value={denied ? 'deny' : file || hidden ? 'link' : 'sub'}
                  onChange={e => {
                    const mode = e.target.value
                    change({ ...value,
                      deniedInboundIds: (mode === 'deny') !== denied ? toggle(deniedInboundIds, id) : deniedInboundIds,
                      subHidden: !file && mode !== 'deny' && (mode === 'link') !== hidden ? toggle(subHidden, id) : subHidden,
                    })
                  }}>
                  {outside(id) ? <option value="allow">{t('accessGroups.outside')}</option> :
                    <>
                      {!file && <option value="sub">{t('accessGroups.subscription')}</option>}
                      <option value="link">{t(file ? 'accessGroups.file' : 'accessGroups.link')}</option>
                    </>}
                  <option value="deny">{t('accessGroups.deny')}</option>
                </Select>}
            </div>
          })}
        </div>
      </details>}
      {!!groupIds.length && !granted.length && <p role="status" className="text-xs text-warning">{t('accessGroups.emptyAccess')}</p>}
    </section>
  )
}

type GroupScreen = { page: 'list' } | { page: 'edit'; group?: AccessGroup } | { page: 'members'; group: AccessGroup }

export function AccessGroups({ groups, users, onClose }: { groups: AccessGroup[]; users: Pick<User, 'id' | 'name' | 'groupIds'>[]; onClose: () => void }) {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const inbounds = useQuery({ queryKey: ['inbounds'], queryFn: api.inbounds.list })
  const [screen, setScreen] = useState<GroupScreen>({ page: 'list' })
  const [confirm, setConfirm] = useState(false)
  const [name, setName] = useState('')
  const [ids, setIds] = useState<number[]>([])
  const [action, setAction] = useState<'add' | 'remove'>('add')
  const [search, setSearch] = useState('')
  const [cap, setCap] = useState(50)
  const save = useMutation({
    mutationFn: (fn: () => Promise<unknown>) => fn(),
    onSuccess: async () => {
      await Promise.all(['users', 'access-groups'].map(key => qc.invalidateQueries({ queryKey: [key] })))
      open({ page: 'list' })
    },
  })
  function open(next: GroupScreen) {
    save.reset()
    setConfirm(false)
    setName(next.page === 'edit' ? next.group?.name ?? '' : '')
    setIds(next.page === 'edit' ? next.group?.inboundIds ?? [] : [])
    setSearch('')
    setCap(50)
    setAction(next.page === 'members' && next.group.memberCount > 0 ? 'remove' : 'add')
    setScreen(next)
  }
  const editing = screen.page === 'edit' ? screen.group : undefined
  const group = screen.page === 'members' ? screen.group : undefined
  const candidates = group ? users.filter(u => !!u.groupIds?.includes(group.id) === (action === 'remove')) : []
  const filtered = candidates.filter(u => u.name.toLowerCase().includes(search.trim().toLowerCase()))
  const selected = new Set(ids)
  const last = action === 'remove' && candidates.some(u => selected.has(u.id) && u.groupIds?.length === 1)
  const error = save.error
  return (
    <Dialog open busy={save.isPending} onClose={onClose} title={screen.page === 'list' ? t('accessGroups.title') :
      group ? group.name : t(editing ? 'accessGroups.edit' : 'accessGroups.create')}>
      <fieldset disabled={save.isPending} className="min-w-0 space-y-4 text-sm">
        {screen.page !== 'list' &&
          <Button size="sm" variant="ghost" onClick={() => open({ page: 'list' })}>
            <ArrowLeft className="size-4" />{t('accessGroups.title')}
          </Button>}
        {screen.page === 'list' &&
          <>
            <p className="text-muted-foreground">{t('accessGroups.intro')}</p>
            {!!groups.length && <div className="max-h-[50vh] divide-y overflow-y-auto rounded-lg border">
              {groups.map(g => <div key={g.id} className="flex flex-wrap items-center gap-1 p-2">
                <button type="button" className="flex min-w-0 flex-1 basis-36 items-center justify-between gap-2 rounded-lg p-2 text-left wrap-anywhere hover:bg-muted"
                  onClick={() => open({ page: 'edit', group: g })}>
                  <span>{g.name}<span className="block text-xs text-muted-foreground">
                    ID {g.id} · {t('accessGroups.inbounds', { count: g.inboundIds?.length ?? 0 })}</span></span>
                  <ChevronRight className="size-4 shrink-0 text-muted-foreground" />
                </button>
                <Button size="sm" variant="secondary" aria-label={t('accessGroups.membersOf', { name: g.name })}
                  onClick={() => open({ page: 'members', group: g })}>
                  {t('accessGroups.members', { count: g.memberCount })}
                </Button>
              </div>)}
            </div>}
            <Button onClick={() => open({ page: 'edit' })}><Plus className="size-4" />{t('accessGroups.create')}</Button>
          </>}
        {screen.page === 'edit' && <>
          <Field label={t('accessGroups.name')}>
            {id => <Input id={id} autoFocus required maxLength={64} value={name} onChange={e => setName(e.target.value)} />}
          </Field>
          {inbounds.isPending ? <p role="status">{t('common.loading')}</p> : inbounds.isError ?
            <p role="alert">{t('users.inboundsError')} <Button size="sm" variant="secondary" onClick={() => inbounds.refetch()}>{t('common.retry')}</Button></p> :
            <>
              <h3 className="font-medium">{t('accessGroups.inbounds', { count: ids.length })}</h3>
              {!!inbounds.data.length && <div className="max-h-64 divide-y overflow-y-auto rounded-lg border">
                {inbounds.data.map(ib => <label key={ib.id} className="flex items-center gap-2 p-3">
                  <input type="checkbox" className="size-4 shrink-0 accent-primary" checked={selected.has(ib.id)}
                    disabled={ids.length >= 500 && !selected.has(ib.id)}
                    onChange={() => setIds(toggle(ids, ib.id))} />
                  <InboundName inbound={ib} />
                </label>)}
              </div>}
              <p className="text-xs text-muted-foreground">{t(ids.length ? 'accessGroups.affectsAll' : 'accessGroups.noInbounds')}</p>
            </>}
          {editing && confirm ?
            <>
              <p role="alert" className="wrap-anywhere">{t('accessGroups.confirmDelete', { name: editing.name })}</p>
              <div className="flex flex-wrap justify-end gap-2">
                <Button variant="secondary" onClick={() => setConfirm(false)}>{t('common.cancel')}</Button>
                <Button variant="danger" onClick={() => save.mutate(() => access.remove(editing.id))}>{t('common.delete')}</Button>
              </div>
            </> :
            <>
              {editing && editing.memberCount > 0 && <p className="text-xs text-muted-foreground">{t('accessGroups.deleteHint')}</p>}
              <div className="flex flex-wrap justify-end gap-2">
                {editing && !editing.memberCount &&
                  <Button variant="ghost" className="mr-auto text-destructive" onClick={() => setConfirm(true)}>{t('common.delete')}</Button>}
                <Button disabled={!name.trim() || !inbounds.isSuccess} onClick={() => save.mutate(() => access.save(editing?.id, { name: name.trim(), inboundIds: ids }))}>
                  {t('common.save')}
                </Button>
              </div>
            </>}
        </>}
        {group && <>
          <Tabs tabs={['remove', 'add'] as const} value={action} label={a => t('accessGroups.' + a)}
            onChange={a => { if (a !== action) { setIds([]); setAction(a); setSearch(''); setCap(50); save.reset() } }} />
          <Input type="search" aria-label={t('accessGroups.search')} placeholder={t('accessGroups.search')} value={search}
            onChange={e => { setSearch(e.target.value); setCap(50) }} />
          {!filtered.length ? <p className="text-muted-foreground">{t('users.nothingFound')}</p> :
            <>
              <div className="flex flex-wrap justify-between gap-1">
                <Button variant="ghost" size="sm" disabled={new Set([...ids, ...filtered.map(u => u.id)]).size > 2000}
                  onClick={() => setIds(Array.from(new Set([...ids, ...filtered.map(u => u.id)])))}>
                  {t('accessGroups.selectAll', { count: filtered.length })}
                </Button>
                <Button variant="ghost" size="sm" disabled={!ids.length} onClick={() => setIds([])}>{t('accessGroups.clear')}</Button>
              </div>
              <div className="max-h-60 divide-y overflow-y-auto rounded-lg border">
                {filtered.slice(0, cap).map(u => <label key={u.id} className="flex items-center gap-2 p-2.5 wrap-anywhere">
                  <input type="checkbox" className="size-4 shrink-0 accent-primary" checked={selected.has(u.id)}
                    disabled={ids.length >= 2000 && !selected.has(u.id)} onChange={() => setIds(toggle(ids, u.id))} />
                  {u.name}
                </label>)}
                {filtered.length > cap && <Button variant="ghost" className="w-full" onClick={() => setCap(cap + 50)}>{t('accessGroups.more')}</Button>}
              </div>
            </>}
          <p className="text-xs text-muted-foreground">{t('accessGroups.memberLimit')}</p>
          {last && <p role="alert" className="text-warning">{t('accessGroups.lastMany')}</p>}
          {action === 'add' && <p className="text-muted-foreground">{t('accessGroups.first')}</p>}
          <div className="flex justify-end">
            <Button disabled={!ids.length || ids.length > 2000} onClick={() => save.mutate(() => access.members(group.id, ids, action))}>
              {t(action === 'add' ? 'accessGroups.addCount' : 'accessGroups.removeCount', { count: ids.length })}
            </Button>
          </div>
        </>}
        {error && <p role="alert" className="text-destructive wrap-anywhere">{error instanceof ApiError ? error.message : t('common.error')}</p>}
      </fieldset>
    </Dialog>
  )
}
