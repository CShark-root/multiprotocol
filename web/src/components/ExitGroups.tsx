import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ArrowDown, ArrowUp, Network, Pencil, Plus, Trash2 } from 'lucide-react'
import type { ExitGroup, RoutingSettings } from '@/lib/api'
import { Button, Dialog, Field, Input, Section, Select } from '@/components/ui'

const strategies = ['priority', 'leastPing', 'leastLoad', 'roundRobin'] as const
const limit = 8
const warpOn = (s: RoutingSettings) => s.warp.registered && s.warp.mode !== 'off'
const transportName = (kind?: string) => kind === 'masque' ? 'MASQUE' : 'WireGuard'

export function useExitLabel(s: RoutingSettings) {
  const { t } = useTranslation()
  return (key: string) => {
    if (key.startsWith('out:')) return s.outbounds.find(o => 'out:' + o.id === key)?.name ?? key
    if (key.startsWith('group:')) return t('groups.label', { name: s.groups?.find(g => 'group:' + g.id === key)?.name ?? key })
    if (key === 'warpAlt') return t('groups.alternate')
    return t(`routing.outbound.${key}`)
  }
}

function useMemberLabel(s: RoutingSettings, remote = false) {
  const { t } = useTranslation()
  const label = useExitLabel(s)
  return (key: string) => {
    if (key !== 'warp' && key !== 'warpAlt') return label(key)
    const kind = key === 'warp' ? s.warp.transport : s.warp.alternate
    return label(key) + ' · ' + (!remote && warpOn(s) && kind ? transportName(kind) : t('groups.unavailable'))
  }
}

export function GroupSummary({ s, group, remote }: { s: RoutingSettings; group: ExitGroup; remote?: boolean }) {
  const { t } = useTranslation()
  const label = useMemberLabel(s, remote)
  return <>
    <p className="text-xs">{t(`groups.strategy.${group.strategy}`)} · {group.members.map(label).join(group.strategy === 'priority' ? ' → ' : ', ')}</p>
    <p className="text-xs text-muted-foreground">{t('groups.failed')} · {t(`routing.outbound.${group.fallback}`)}</p>
  </>
}

function newGroup(): ExitGroup {
  const id = Array.from(crypto.getRandomValues(new Uint8Array(10)), b => b.toString(16).padStart(2, '0')).join('')
  return { id, name: '', strategy: 'priority', fallback: 'block', members: [] }
}

type Props = { s: RoutingSettings; edit: (fn: (d: RoutingSettings) => void) => void }

export function ExitGroups({ s, edit }: Props) {
  const { t } = useTranslation()
  const [editing, setEditing] = useState<ExitGroup | null>(null)
  const groups = s.groups ?? []
  return (
    <Section icon={<Network />} title={t('groups.title')} hint={t('groups.hint')}>
      {groups.length > 0 && <ul className="mb-3 divide-y rounded-xl border">
        {groups.map(g => {
          const used = [...s.rules, ...s.presets.countries].some(r => r.outbound === 'group:' + g.id)
          return <li key={g.id} className="flex items-start gap-2 p-3">
            <div className="min-w-0 flex-1 space-y-1 wrap-anywhere">
              <p className="text-sm font-medium">{g.name}</p>
              <GroupSummary s={s} group={g} />
              <p className="text-xs text-muted-foreground">{t(used ? 'groups.used' : 'groups.unused')}</p>
            </div>
            <div className="flex">
              <Button variant="ghost" size="icon" aria-label={t('common.edit') + ' ' + g.name} onClick={() => setEditing(g)}><Pencil className="size-4" /></Button>
              <Button variant="ghost" size="icon" aria-label={t('common.delete') + ' ' + g.name} disabled={used}
                onClick={() => edit(d => { d.groups = d.groups?.filter(x => x.id !== g.id) })}><Trash2 className="size-4" /></Button>
            </div>
          </li>
        })}
      </ul>}
      {groups.length < limit && <Button variant="secondary" size="sm" onClick={() => setEditing(newGroup())}>
        <Plus className="size-4" /> {t('groups.add')}
      </Button>}
      {editing && <GroupDialog s={s} group={editing} close={() => setEditing(null)} save={group => {
        edit(d => {
          const list = d.groups ??= []
          const i = list.findIndex(g => g.id === group.id)
          if (i < 0) list.push(group)
          else list[i] = group
        })
        setEditing(null)
      }} />}
    </Section>
  )
}

function GroupDialog({ s, group, close, save }: {
  s: RoutingSettings; group: ExitGroup; close: () => void; save: (g: ExitGroup) => void
}) {
  const { t } = useTranslation()
  const [g, set] = useState(group)
  const label = useMemberLabel(s)
  const choices = [
    ...(warpOn(s) ? s.warp.alternate ? ['warp', 'warpAlt'] : ['warp'] : []),
    ...s.outbounds.filter(o => o.id).map(o => 'out:' + o.id),
    'direct', 'ipv4',
  ].filter(id => !g.members.includes(id))
  const move = (i: number, by: number) => {
    const members = [...g.members]
    const [item] = members.splice(i, 1)
    members.splice(i + by, 0, item)
    set({ ...g, members })
  }
  const duplicate = s.groups?.some(x => x.id !== g.id && x.name.toLowerCase() === g.name.trim().toLowerCase())
  const valid = !duplicate && g.name.trim() && g.members.length >= 2 && [...g.name.trim()].length <= 64
  const direct = g.fallback === 'direct' || g.members.some(id => id === 'direct' || id === 'ipv4')
  const cascade = s.outbounds.some(o => o.server && g.members.includes('out:' + o.id))
  return (
    <Dialog open title={t('groups.editor')} onClose={close}>
      <form className="space-y-4" onSubmit={e => { e.preventDefault(); if (valid) save({ ...g, name: g.name.trim() }) }}>
        <Field label={t('routing.ruleName')} error={duplicate ? t('groups.duplicate') : undefined}>
          {id => <Input id={id} autoFocus required value={g.name} maxLength={64} onChange={e => set({ ...g, name: e.target.value })} />}
        </Field>
        <Field label={t('groups.mode')} hint={t(`groups.help.${g.strategy}`)}>
          {id => <Select id={id} value={g.strategy} onChange={e => set({ ...g, strategy: e.target.value as ExitGroup['strategy'] })}>
            {strategies.map(mode => <option key={mode} value={mode}>{t(`groups.strategy.${mode}`)}</option>)}
          </Select>}
        </Field>
        <div className="space-y-2">
          <p className="text-sm font-medium">{t('groups.members')}</p>
          {g.members.length > 0 && <ol className="divide-y rounded-xl border">
            {g.members.map((key, i) => <li key={key} className="flex items-center px-2 py-1">
              <span className="min-w-0 flex-1 text-sm wrap-anywhere">{i + 1}. {label(key)}</span>
              {g.strategy === 'priority' && <>
                <Button variant="ghost" size="icon" aria-label={t('routing.up') + ' ' + label(key)} disabled={i === 0} onClick={() => move(i, -1)}><ArrowUp className="size-4" /></Button>
                <Button variant="ghost" size="icon" aria-label={t('routing.down') + ' ' + label(key)} disabled={i === g.members.length - 1} onClick={() => move(i, 1)}><ArrowDown className="size-4" /></Button>
              </>}
              <Button variant="ghost" size="icon" aria-label={t('common.delete') + ' ' + label(key)}
                onClick={() => set({ ...g, members: g.members.filter(m => m !== key) })}><Trash2 className="size-4" /></Button>
            </li>)}
          </ol>}
          {g.members.length < limit && choices.length > 0 && <Select aria-label={t('groups.addMember')} value="" onChange={e => {
            if (e.target.value) set({ ...g, members: [...g.members, e.target.value] })
          }}>
            <option value="">{t('groups.addMember')}</option>
            {choices.map(id => <option key={id} value={id}>{label(id)}</option>)}
          </Select>}
          {!s.warp.alternate && <p className="text-xs text-muted-foreground">{t('groups.warpHint')}</p>}
          {s.outbounds.some(o => !o.id) && <p className="text-xs text-muted-foreground">{t('groups.applyFirst')}</p>}
        </div>
        <Field label={t('groups.failed')}>
          {id => <Select id={id} value={g.fallback} onChange={e => set({ ...g, fallback: e.target.value as ExitGroup['fallback'] })}>
            <option value="block">{t('routing.outbound.block')}</option>
            <option value="direct">{t('routing.outbound.direct')}</option>
          </Select>}
        </Field>
        {direct && <p className="text-xs text-warning">{t('groups.directWarning')}</p>}
        {cascade && <p className="text-xs text-warning">{t('groups.cascadeWarning')}</p>}
        <div className="flex justify-end gap-2">
          <Button variant="secondary" onClick={close}>{t('common.cancel')}</Button>
          <Button type="submit" disabled={!valid}>{t('routing.ruleDone')}</Button>
        </div>
      </form>
    </Dialog>
  )
}
