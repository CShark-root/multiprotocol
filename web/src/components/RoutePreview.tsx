import { GroupSummary, useExitLabel } from '@/components/ExitGroups'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useMutation, useQuery } from '@tanstack/react-query'
import { Waypoints } from 'lucide-react'
import { api, ApiError, type RouteQuery, type RouteResult, type RoutingSettings, type UserOption } from '@/lib/api'
import { Button, Dialog, Field, Input, Select } from './ui'

type Props = { saved: RoutingSettings; draft?: RoutingSettings; users: UserOption[] }

export function RoutePreview(props: Props) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <div className="flex justify-end">
      <Button variant="secondary" onClick={() => setOpen(true)} aria-haspopup="dialog">
        <Waypoints className="size-4" /> {t('routePreview.title')}
      </Button>
      <Dialog open={open} onClose={() => setOpen(false)} title={t('routePreview.title')} description={t('routePreview.hint')}>
        <PreviewForm {...props} />
      </Dialog>
    </div>
  )
}

function PreviewForm({ saved, draft, users }: Props) {
  const { t } = useTranslation()
  const nodes = useQuery({ queryKey: ['nodes'], queryFn: api.nodes.list })
  const [q, setQ] = useState<RouteQuery>({
    target: '', resolved: '', network: 'tcp', port: 443, core: 'xray', node: 0, user: 0, bitTorrent: false,
  })
  const run = useMutation({ mutationFn: () => api.routing.preview(q, draft) })
  const edit = (value: Partial<RouteQuery>) => {
    run.reset()
    setQ(old => ({ ...old, ...value }))
  }
  const result = run.data
  const unchanged = result?.draft && JSON.stringify(result.draft) === JSON.stringify(result.saved) &&
    result.draft.steps.every(({ exit }) => !exit.startsWith('group:') ||
      JSON.stringify(saved.groups?.find(g => 'group:' + g.id === exit)) === JSON.stringify(draft?.groups?.find(g => 'group:' + g.id === exit)))
  return (
    <form className="space-y-4" onSubmit={e => { e.preventDefault(); if (!run.isPending) run.mutate() }}>
      <Field label={t('routePreview.target')}>
        {id => <Input id={id} autoFocus required autoCapitalize="none" spellCheck={false} value={q.target} maxLength={254}
          placeholder="example.com" onChange={e => edit({ target: e.target.value, resolved: '' })} />}
      </Field>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label={t('routePreview.port')}>
          {id => <Input id={id} required type="number" min={1} max={65535} value={q.port || ''} onChange={e => edit({ port: Number(e.target.value) })} />}
        </Field>
        <Field label={t('routePreview.network')}>
          {id => <Select id={id} value={q.network} onChange={e => edit({ network: e.target.value as RouteQuery['network'] })}>
            <option value="tcp">TCP</option><option value="udp">UDP</option>
          </Select>}
        </Field>
        <Field label={t('routePreview.core')}>
          {id => <Select id={id} value={q.core} onChange={e => edit({ core: e.target.value as RouteQuery['core'], resolved: '', user: 0, bitTorrent: false })}>
            <option value="xray">Xray</option><option value="singbox">sing-box</option><option value="hysteria">Hysteria 2</option>
          </Select>}
        </Field>
        <Field label={t('routePreview.node')}>
          {id => <Select id={id} value={q.node} onChange={e => edit({ node: Number(e.target.value) })}>
            <option value={0}>{t('routePreview.main')}</option>
            {nodes.data?.map(n => <option key={n.id} value={n.id}>{n.name}</option>)}
          </Select>}
        </Field>
      </div>
      {nodes.isError && <p role="alert" className="text-sm text-destructive">{t('common.error')}</p>}
      <details className="text-sm">
        <summary className="cursor-pointer">{t('routePreview.advanced')}</summary>
        <div className="mt-3 space-y-3">
          {q.core !== 'singbox' && <Field label={t('routePreview.resolved')}>
            {id => <Input id={id} value={q.resolved} maxLength={45} onChange={e => edit({ resolved: e.target.value })} />}
          </Field>}
          {q.core !== 'hysteria' && <>
            <Field label={t('routePreview.user')}>
              {id => <Select id={id} value={q.user} onChange={e => edit({ user: Number(e.target.value) })}>
                <option value={0}>{t('routePreview.any')}</option>
                {users.map(u => <option key={u.id} value={u.id}>{u.name}</option>)}
              </Select>}
            </Field>
            <label className="flex items-center gap-2"><input type="checkbox" checked={q.bitTorrent} onChange={e => edit({ bitTorrent: e.target.checked })} />{t('routePreview.bt')}</label>
          </>}
        </div>
      </details>
      <Button type="submit" disabled={run.isPending || !q.target.trim()}>{run.isPending ? t('common.loading') : t('routePreview.run')}</Button>
      {run.isError && <p role="alert" className="text-sm text-destructive">
        {run.error instanceof ApiError ? t(run.error.code === 'bad_target' ? 'routePreview.invalid' : 'routePreview.badDraft') : t('common.error')}
      </p>}
      {result && <div aria-live="polite" className="space-y-3 text-sm wrap-anywhere">
        <p className="text-xs text-muted-foreground">{t('routePreview.order')}</p>
        {result.draft && draft && <Result title={t('routePreview.draft')} data={result.draft} settings={draft} />}
        {result.draft && <p>{t(unchanged ? 'routePreview.same' : 'routePreview.changed')}</p>}
        {!unchanged && <Result title={t('routePreview.saved')} data={result.saved} settings={saved} />}
        {q.core !== 'xray' && <p className="text-xs text-muted-foreground">{t(q.core === 'hysteria' ? 'routePreview.hyHint' : 'routePreview.sbHint')}</p>}
        <p className="text-xs text-muted-foreground">{t('routePreview.notApplied')}</p>
      </div>}
    </form>
  )
}

const presets = {
  'preset:private': 'blockPrivate', 'preset:smtp': 'blockSmtp', 'preset:bittorrent': 'blockBittorrent',
  'preset:ads': 'blockAds', 'preset:google-ipv4': 'googleIpv4',
} as const

function Result({ title, data, settings }: { title: string; data: RouteResult; settings: RoutingSettings }) {
  const { t } = useTranslation()
  const exitLabel = useExitLabel(settings)
  const name = (step: RouteResult['steps'][number]) => {
    if (!step.index) return t('routePreview.fallback')
    if (Object.hasOwn(presets, step.rule)) return t(`routing.presets.${presets[step.rule as keyof typeof presets]}`)
    if (step.rule.startsWith('country:')) return t('routePreview.country') + ' ' + step.rule.slice(8).toUpperCase()
    if (step.rule === 'preset:dns-deny') return t('localDNS.deny')
    return step.rule.replace(/^preset:warp-/, 'WARP · ') || t('routePreview.rule')
  }
  return <section className="space-y-2 border-t pt-3">
    <h3 className="font-semibold">{title}</h3>
    {data.steps.length > 1 && <p className="text-xs text-muted-foreground">{t('routePreview.unknown')}</p>}
    {data.steps.map((step, i) => <div key={i}>
      <span>{step.index > 0 && '#' + step.index + ' '}{name(step)} → </span>
      <strong>{exitLabel(step.exit)}</strong>
      {settings.groups?.filter(g => 'group:' + g.id === step.exit).map(group => <GroupSummary key={group.id} s={settings} group={group} remote={data.remoteWarp} />)}
      {step.reason && <p className="text-xs text-muted-foreground">{t(`routePreview.${step.reason === 'user' ? 'userCondition' : step.reason}`)}</p>}
    </div>)}
    {data.dnsMode && <p>{data.dnsMode === 'geo' ? t('routePreview.dnsGeo') :
      <>{t(`routePreview.${data.dnsMode === 'main' ? 'dns' : data.dnsMode}`)} {data.dnsMode !== 'deny' && <>· {data.dns} </>}· {t(`routing.dnsStrategies.${data.strategy}`)}</>}</p>}
    {data.remoteWarp && <p className="text-xs text-muted-foreground">{t('routePreview.remoteWarp')}</p>}
    {data.skipped > 0 && <p className="text-xs text-muted-foreground">{t('routePreview.skip', { n: data.skipped })}</p>}
  </section>
}
