import { useEffect, useState, type FormEvent } from 'react'
import { useLocation, useNavigate } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Archive, Activity, Cpu, Check, Users, Network, Download, Globe, KeyRound, Monitor, RefreshCw, Send, ShieldCheck, ShieldOff } from 'lucide-react'
import { ApiError, api, basePath, coreVersions, extras, type DomainForm, type DomainInfo, type PanelSettings, type SubSettings } from '@/lib/api'
import { Badge, Button, Dialog, Field, Input, PageHeader, Select, Switch, Tabs, useSavedTab, Section } from '@/components/ui'
import { Integrations } from '@/components/Integrations'
import { RestoreBackup } from '@/components/RestoreBackup'
import { CopyButton, QrImage } from '@/components/share'
import { isNewer } from '@/lib/versions'

const tabs = ['access', 'security', 'subscriptions', 'integrations', 'data', 'maintenance'] as const
type Tab = (typeof tabs)[number]

export function SettingsPage() {
  const { t } = useTranslation()
  const [tab, choose] = useSavedTab<Tab>('settings.tab', tabs, { telegram: 'integrations' })
  const hash = useLocation({ select: location => location.hash })
  const navigate = useNavigate()
  function chooseTab(next: Tab) {
    choose(next)
    if (hash === 'panel-update' || hash === 'core-update') {
      void navigate({ to: '/settings', hash: '', replace: true, resetScroll: false })
    }
  }
  useEffect(() => {
    if (hash !== 'panel-update' && hash !== 'core-update') return
    choose('maintenance')
    const frame = requestAnimationFrame(() => document.getElementById(hash)?.scrollIntoView())
    return () => cancelAnimationFrame(frame)
  }, [hash])
  return (
    <>
      <PageHeader title={t('settings.title')} subtitle={t('settings.subtitle')} actions={<Button variant="secondary" onClick={() => navigate({ to: '/welcome' })}>{t('welcome.title')}</Button>} />
      <div className="mx-auto max-w-3xl">
        <div className="[&>[role=tablist]]:grid [&>[role=tablist]]:grid-cols-2 sm:[&>[role=tablist]]:grid-cols-3 md:[&>[role=tablist]]:flex md:[&_[role=tab]]:px-2">
          <Tabs tabs={tabs} value={tab} onChange={chooseTab} label={(v) => t(`settings.tab_${v}`)} />
        </div>
        <div className="space-y-4">
          {tab === 'access' && (
            <>
              <AddressCard />
              <DomainCard />
            </>
          )}
          {tab === 'security' && (
            <>
              <TotpCard />
              <PasswordCard />
              <SessionsCard />
            </>
          )}
          {tab === 'subscriptions' && <SubscriptionCard />}
          {tab === 'integrations' && <><TelegramCard /><Integrations /></>}
          {tab === 'data' && (
            <>
              <BackupCard />
              <TrafficHistoryCard />
            </>
          )}
          {tab === 'maintenance' && (
            <>
              <div id="panel-update" className="scroll-mt-20"><UpdateCard /></div>
              <CoresAutoCard />
              <div id="core-update" className="scroll-mt-20"><CoreVersionsCard /></div>
            </>
          )}
        </div>
      </div>
    </>
  )
}


/** Asks for the admin password right before a sensitive action. */
function PasswordPrompt({
  open,
  title,
  text,
  confirm,
  danger,
  busy,
  error,
  onConfirm,
  onClose,
}: {
  open: boolean
  title: string
  text?: string
  confirm: string
  danger?: boolean
  busy?: boolean
  error?: string
  onConfirm: (password: string) => void
  onClose: () => void
}) {
  const { t } = useTranslation()
  const [password, setPassword] = useState('')
  useEffect(() => {
    if (!open) setPassword('')
  }, [open])
  return (
    <Dialog open={open} onClose={onClose} title={title} description={text}>
      <form
        className="space-y-4"
        onSubmit={(e: FormEvent) => {
          e.preventDefault()
          onConfirm(password)
        }}
      >
        <Field label={t('settings.currentPassword')} error={error}>
          {(id) => <Input id={id} type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" autoFocus required />}
        </Field>
        <div className="flex justify-end gap-2">
          <Button type="button" variant="secondary" onClick={onClose}>
            {t('common.cancel')}
          </Button>
          <Button type="submit" variant={danger ? 'danger' : 'primary'} disabled={busy || !password}>
            {confirm}
          </Button>
        </div>
      </form>
    </Dialog>
  )
}

const randomPath = () => {
  const abc = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789'
  const b = crypto.getRandomValues(new Uint8Array(20))
  return Array.from(b, (x) => abc[x % abc.length]).join('')
}

function fieldError(err: unknown, field: string) {
  return err instanceof ApiError && err.field === field ? err.message : undefined
}

function LoadState({ query }: { query: { isError: boolean; isFetching: boolean; refetch: () => Promise<unknown> } }) {
  const { t } = useTranslation()
  if (!query.isError) return <p role="status" className="text-sm text-muted-foreground">{t('common.loading')}</p>
  return (
    <div role="alert" className="flex items-center gap-3 text-sm text-destructive">
      {t('common.error')}
      <Button variant="secondary" size="sm" disabled={query.isFetching} onClick={() => query.refetch()}>{t('common.retry')}</Button>
    </div>
  )
}

export function AddressCard({ host, onHost }: { host?: string; onHost?: (v: string) => void } = {}) {
  const { t } = useTranslation()
  const q = useQuery({ queryKey: ['settings', 'panel'], queryFn: api.settings.panel })
  const [form, setForm] = useState<PanelSettings | null>(null)
  const [asking, setAsking] = useState(false)
  const [newUrl, setNewUrl] = useState('')
  const [restarting, setRestarting] = useState(false)
  useEffect(() => {
    if (q.data && !form) setForm(q.data.settings)
  }, [q.data, form])

  const save = useMutation({
    mutationFn: (password: string) => api.settings.savePanel({ ...form!, publicHost: host ?? form!.publicHost, password }),
    // A port or address problem is shown at its field: close the prompt.
    onError: (e) => e instanceof ApiError && ['port', 'publicHost'].includes(e.field ?? '') && setAsking(false),
    onSuccess: (r) => {
      setNewUrl(r.url)
      setAsking(false)
      q.refetch()
    },
  })
  const restart = useMutation({ mutationFn: api.settings.restart, onSuccess: () => setRestarting(true) })

  if (!form || !q.data) return <Section icon={<Monitor className="h-4 w-4" />} title={t('settings.address')}><LoadState query={q} /></Section>
  const set = <K extends keyof PanelSettings>(k: K, v: PanelSettings[K]) => setForm({ ...form, [k]: v })
  const err = (f: string) => fieldError(save.error, f)
  const generalError = save.error instanceof ApiError && !['port', 'password', 'publicHost'].includes(save.error.field ?? '') ? save.error.message : ''

  return (
    <Section icon={<Monitor className="h-4 w-4" />} title={t('settings.address')} hint={t('settings.addressHint')}>
      <form
        className="space-y-4"
        onSubmit={(e: FormEvent) => {
          e.preventDefault()
          save.reset()
          setAsking(true)
        }}
      >
        <Field label={t('settings.publicHost')} hint={t('settings.publicHostHint')} error={err('publicHost')}>
          {(id) => <Input id={id} value={host ?? form.publicHost} onChange={(e) => onHost ? onHost(e.target.value.trim()) : set('publicHost', e.target.value.trim())} />}
        </Field>
        <div className="grid gap-4 sm:grid-cols-[8rem_1fr]">
          <Field label={t('settings.port')} error={err('port')}>
            {(id) => <Input id={id} inputMode="numeric" value={String(form.port)} onChange={(e) => set('port', Number(e.target.value.replace(/\D/g, '')) || 0)} />}
          </Field>
          <Field label={t('settings.decoy')}>
            {(id) => (
              <Select id={id} value={form.decoy} onChange={(e) => set('decoy', e.target.value as PanelSettings['decoy'])}>
                <option value="404">{t('settings.decoy404')}</option>
                <option value="drop">{t('settings.decoyDrop')}</option>
              </Select>
            )}
          </Field>
        </div>
        {(['basePath', 'subPath'] as const).map((k) => (
          <Field key={k} label={t(`settings.${k}`)} hint={t(`settings.${k}Hint`)}>
            {(id) => (
              <div className="flex gap-2">
                <Input id={id} value={form[k]} onChange={(e) => set(k, e.target.value.trim())} className="font-mono" />
                <Button type="button" variant="secondary" className="shrink-0" onClick={() => set(k, randomPath())} title={t('settings.regenerate')}>
                  <RefreshCw className="h-4 w-4" />
                </Button>
              </div>
            )}
          </Field>
        ))}
        {!asking && generalError && <p className="text-sm text-destructive">{generalError}</p>}
        <Button type="submit" disabled={save.isPending}>
          {t('settings.save')}
        </Button>
      </form>

      <PasswordPrompt
        open={asking}
        title={t('settings.confirmTitle')}
        text={t('settings.confirmPasswordHint')}
        confirm={t('settings.save')}
        busy={save.isPending}
        error={err('password') ? t('settings.wrongPassword') : generalError || undefined}
        onConfirm={(pw) => save.mutate(pw)}
        onClose={() => setAsking(false)}
      />

      {(newUrl || q.data.pending) && (
        <div className="mt-4 space-y-3 rounded-xl bg-accent p-4 text-sm text-accent-foreground">
          <p>{newUrl ? t('settings.saved') : t('settings.pending')}</p>
          {newUrl && (
            <div className="flex items-center gap-2">
              <code className="min-w-0 flex-1 truncate rounded-lg bg-card px-2.5 py-1.5 text-xs text-foreground">{newUrl}</code>
              <CopyButton text={newUrl} />
            </div>
          )}
          {restarting ? (
            <p className="font-medium">
              {t('settings.restarting')}{' '}
              {newUrl && (
                <a href={newUrl} className="underline">
                  {newUrl}
                </a>
              )}
            </p>
          ) : q.data.restartSupported ? (
            <Button variant="primary" size="sm" disabled={restart.isPending} onClick={() => restart.mutate()}>
              <RefreshCw className="h-4 w-4" />
              {t('settings.restart')}
            </Button>
          ) : (
            <p className="text-xs">{t('settings.restartManual')}</p>
          )}
        </div>
      )}
    </Section>
  )
}

function TrafficHistoryCard() {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['settings', 'traffic'], queryFn: api.settings.traffic })
  const save = useMutation({
    mutationFn: api.settings.saveTraffic,
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['settings', 'traffic'] })
      qc.invalidateQueries({ queryKey: ['traffic-minutes'] })
    },
  })
  return (
    <Section icon={<Activity className="h-4 w-4" />} title={t('settings.trafficHistory')} hint={t('settings.trafficHistoryHint')}>
      <div className="flex items-start justify-between gap-4">
        <div className="text-sm">
          <div className="font-medium">{t('settings.trafficHistoryToggle')}</div>
          <p className="mt-1 text-xs text-muted-foreground">{t('settings.trafficHistoryRetention')}</p>
        </div>
        <Switch
          checked={q.data?.detailed ?? false}
          disabled={!q.data || q.isError || save.isPending}
          onChange={(detailed) => save.mutate({ detailed })}
          label={t('settings.trafficHistoryToggle')}
        />
      </div>
      {q.isError && <LoadState query={q} />}
      {save.isError && <p className="mt-3 text-sm text-destructive">{t('common.error')}</p>}
    </Section>
  )
}

function PasswordCard() {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const [current, setCurrent] = useState('')
  const [next, setNext] = useState('')
  const change = useMutation({
    mutationFn: () => api.account.changePassword(current, next),
    onSuccess: () => {
      setCurrent('')
      setNext('')
      return qc.invalidateQueries({ queryKey: ['account', 'sessions'] })
    },
  })
  return (
    <Section icon={<KeyRound className="h-4 w-4" />} title={t('settings.password')} hint={t('settings.passwordHint')}>
      <form
        className="space-y-3"
        onSubmit={(e: FormEvent) => {
          e.preventDefault()
          change.mutate()
        }}
      >
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label={t('settings.currentPassword')} error={change.error instanceof ApiError && change.error.code === 'wrong_password' ? t('settings.wrongPassword') : undefined}>
            {(id) => <Input id={id} type="password" value={current} onChange={(e) => setCurrent(e.target.value)} autoComplete="current-password" required />}
          </Field>
          <Field label={t('settings.newPassword')} hint={t('auth.passwordHint')} error={change.error instanceof ApiError && change.error.code === 'validation' ? t('wizard.passwordLength') : undefined}>
            {(id) => <Input id={id} type="password" value={next} onChange={(e) => setNext(e.target.value)} autoComplete="new-password" minLength={10} required />}
          </Field>
        </div>
        {change.isSuccess && <p className="text-sm text-success">{t('settings.passwordChanged')}</p>}
        {change.isError && !(change.error instanceof ApiError && ['validation', 'wrong_password'].includes(change.error.code)) && (
          <p role="alert" className="text-sm text-destructive">{change.error instanceof ApiError && change.error.status === 429 ? t('auth.rateLimited') : t('common.error')}</p>
        )}
        <Button type="submit" variant="secondary" disabled={change.isPending}>
          {t('settings.changePassword')}
        </Button>
      </form>
    </Section>
  )
}

export function TotpCard() {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const account = useQuery({ queryKey: ['account'], queryFn: api.account.get })
  const [setup, setSetup] = useState<{ secret: string; uri: string } | null>(null)
  const [disabling, setDisabling] = useState(false)
  const [code, setCode] = useState('')
  const [password, setPassword] = useState('')
  const refresh = () => qc.invalidateQueries({ queryKey: ['account'] })
  const begin = useMutation({ mutationFn: api.account.totpSetup, onSuccess: (s) => setSetup(s) })
  const enable = useMutation({
    mutationFn: () => api.account.totpEnable(setup!.secret, code, password),
    onSuccess: () => {
      setSetup(null)
      begin.reset()
      setPassword('')
      setCode('')
      qc.setQueryData(['account'], { ...account.data, totpEnabled: true })
      return refresh()
    },
  })
  const disable = useMutation({
    mutationFn: () => api.account.totpDisable(password, code),
    onSuccess: () => {
      setDisabling(false)
      setPassword('')
      setCode('')
      qc.setQueryData(['account'], { ...account.data, totpEnabled: false })
      return refresh()
    },
  })
  const on = account.data?.totpEnabled
  const codeInput = (id: string) => (
    <Input
      id={id}
      value={code}
      onChange={(e) => setCode(e.target.value.replace(/\D/g, '').slice(0, 6))}
      inputMode="numeric"
      autoComplete="one-time-code"
      className="text-center font-mono tracking-[0.3em]"
      required
    />
  )
  const errText = (e: unknown) => {
    if (e instanceof ApiError && e.code === 'invalid_totp') return t('auth.invalidCode')
    if (e instanceof ApiError && e.code === 'wrong_password') return t('settings.wrongPassword')
    if (e instanceof ApiError && e.status === 429) return t('auth.rateLimited')
    return t('common.error')
  }
  const cancel = () => {
    setSetup(null)
    setDisabling(false)
    setPassword('')
    setCode('')
    begin.reset()
    enable.reset()
    disable.reset()
  }
  if (account.isPending || account.isError) return (
    <Section icon={<ShieldCheck className="size-4" />} title={t('settings.totp')}>
      {account.isPending ? t('common.loading') : <Button variant="secondary" onClick={() => account.refetch()}>{t('common.retry')}</Button>}
    </Section>
  )

  return (
    <Section icon={on ? <ShieldCheck className="h-4 w-4" /> : <ShieldOff className="h-4 w-4" />} title={t('settings.totp')}>
      <div className="flex items-center gap-2 text-sm">
        <Badge tone={on ? 'success' : 'warning'}>{on ? 'ON' : 'OFF'}</Badge>
        <span className="text-muted-foreground">{on ? t('settings.totpOn') : t('settings.totpOff')}</span>
      </div>

      {begin.isError && <p role="alert" className="mt-3 text-sm text-destructive">{errText(begin.error)}</p>}
      {!on && !setup && (
        <Button className="mt-4" onClick={() => begin.mutate()} disabled={begin.isPending}>
          {t('settings.totpEnable')}
        </Button>
      )}
      {!on && setup && (
        <form
          className="mt-4 space-y-3"
          onSubmit={(e: FormEvent) => {
            e.preventDefault()
            enable.mutate()
          }}
        >
          <p className="text-sm text-muted-foreground">{t('settings.totpScan')}</p>
          <div className="flex justify-center">
            <QrImage text={setup.uri} size={180} />
          </div>
          <details className="text-xs text-muted-foreground">
            <summary className="cursor-pointer">{t('settings.totpManual')}</summary>
            <div className="mt-2 flex items-center gap-2">
              <code className="min-w-0 flex-1 break-all rounded-lg bg-muted px-2 py-1">{setup.secret}</code>
              <CopyButton text={setup.secret} />
            </div>
          </details>
          <Field label={t('settings.currentPassword')}>
            {(id) => <Input id={id} type="password" value={password} autoComplete="current-password" onChange={(e) => setPassword(e.target.value)} required />}
          </Field>
          <Field label={t('settings.code')}>
            {codeInput}
          </Field>
          {enable.isError && <p role="alert" className="text-sm text-destructive">{errText(enable.error)}</p>}
          <div className="flex flex-wrap gap-2">
            <Button type="button" variant="secondary" disabled={enable.isPending} onClick={cancel}>{t('common.cancel')}</Button>
            <Button type="submit" disabled={enable.isPending || !password || code.length !== 6}>{t('settings.totpConfirm')}</Button>
          </div>
        </form>
      )}
      {on && (
        <Button className="mt-4" variant="secondary" size="sm" onClick={() => setDisabling(true)}>
          {t('settings.totpDisable')}
        </Button>
      )}
      <Dialog open={disabling} busy={disable.isPending} onClose={cancel} title={t('settings.totpDisableTitle')} description={t('settings.totpDisableHint')}>
        <form
          className="space-y-4"
          onSubmit={(e: FormEvent) => {
            e.preventDefault()
            disable.mutate()
          }}
        >
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label={t('settings.currentPassword')}>
              {(id) => <Input id={id} type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" autoFocus required />}
            </Field>
            <Field label={t('settings.code')}>{codeInput}</Field>
          </div>
          {disable.error && <p className="text-sm text-destructive">{errText(disable.error)}</p>}
          <div className="flex justify-end gap-2">
            <Button type="button" variant="secondary" disabled={disable.isPending} onClick={cancel}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" variant="danger" disabled={disable.isPending || !password || code.length !== 6}>
              {t('settings.totpDisable')}
            </Button>
          </div>
        </form>
      </Dialog>
    </Section>
  )
}

function SessionsCard() {
  const { t, i18n } = useTranslation()
  const sessions = useQuery({ queryKey: ['account', 'sessions'], queryFn: api.account.sessions, refetchInterval: 30_000 })
  const revoke = useMutation({ mutationFn: api.account.revokeSession, onSuccess: () => sessions.refetch() })
  const others = useMutation({ mutationFn: api.account.revokeOthers, onSuccess: () => sessions.refetch() })
  const shortUA = (ua: string) => ua.match(/(Firefox|Edg|Chrome|Safari|Opera)\/[\d.]+/)?.[0]?.replace('Edg', 'Edge') ?? (ua.slice(0, 40) || '—')

  return (
    <Section icon={<Monitor className="h-4 w-4" />} title={t('settings.sessions')} hint={t('settings.sessionsHint')}>
      {sessions.isPending && <p role="status">{t('common.loading')}</p>}
      {sessions.isError && <Button variant="secondary" onClick={() => sessions.refetch()}>{t('common.retry')}</Button>}
      {(revoke.isError || others.isError) && <p role="alert" className="text-sm text-destructive">{t('common.error')}</p>}
      <ul className="divide-y text-sm">
        {(sessions.data ?? []).map((s) => (
          <li key={s.id} className="flex items-center gap-3 py-2.5">
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-2">
                <span className="truncate">{shortUA(s.userAgent)}</span>
                {s.current && <Badge tone="success">{t('settings.thisDevice')}</Badge>}
              </div>
              <div className="text-xs text-muted-foreground">
                {s.ip} · {new Date(s.createdAt).toLocaleString(i18n.language)} · {t('settings.until', { time: new Date(s.expiresAt).toLocaleTimeString(i18n.language) })}
              </div>
            </div>
            {!s.current && (
              <Button variant="ghost" size="sm" disabled={revoke.isPending || others.isPending} onClick={() => { others.reset(); revoke.mutate(s.id) }}>
                {t('settings.revoke')}
              </Button>
            )}
          </li>
        ))}
      </ul>
      {(sessions.data?.length ?? 0) > 1 && (
        <Button className="mt-3" variant="secondary" size="sm" onClick={() => { revoke.reset(); others.mutate() }} disabled={revoke.isPending || others.isPending}>
          {t('settings.revokeOthers')}
        </Button>
      )}
    </Section>
  )
}

function domainForm(d: DomainInfo): DomainForm {
  const { provider, zoneId, proxied, wildcard, name, ipMode, ip, staging } = d
  return { provider, zoneId, proxied, wildcard, name, ipMode, ip, staging, token: '', adopt: false }
}

export function DomainCard({ onSaved }: { onSaved?: (host: string) => void } = {}) {
  const { t, i18n } = useTranslation()
  const qc = useQueryClient()
  const lng = i18n.language
  const [issuing, setIssuing] = useState(false)
  const q = useQuery({
    queryKey: ['domain'],
    queryFn: api.domain.get,
    // While a certificate is being issued, follow its steps.
    refetchInterval: (query) => (issuing || query.state.data?.status.progress ? 2000 : query.state.data?.provider === 'cloudflare' ? 60000 : false),
  })
  const d = q.data
  const [form, setForm] = useState<DomainForm | null>(null)
  const [error, setError] = useState<Record<string, string>>({})
  const [confirmDelete, setConfirmDelete] = useState(false)
  const [previousAttempt, setPreviousAttempt] = useState('')
  useEffect(() => {
    if (d && !form) setForm(domainForm(d))
  }, [d, form])
  useEffect(() => {
    // Issuance is over once a newer attempt is recorded and no step is running.
    if (issuing && d && !d.status.progress && d.status.lastAttempt !== previousAttempt) setIssuing(false)
  }, [d, issuing, previousAttempt])

  const save = useMutation({
    mutationFn: () => api.domain.save(form!),
    onSuccess: (data) => {
      qc.setQueryData(['domain'], data)
      setForm(domainForm(data))
      onSaved?.(data.domain)
      setError({})
    },
    onError: (err) => setError(err instanceof ApiError && err.field ? { [err.field]: err.message } : { form: t('common.error') }),
  })
  const issue = useMutation({
    mutationFn: api.domain.issue,
    onSuccess: () => {
      setPreviousAttempt(d?.status.lastAttempt ?? '')
      setIssuing(true)
    },
  })
  const remove = useMutation({
    mutationFn: api.domain.remove,
    onSuccess: (data) => {
      qc.setQueryData(['domain'], data)
      setForm(domainForm(data))
      setError({})
      onSaved?.('')
      setConfirmDelete(false)
    },
  })

  if (q.isError) return <Section icon={<Globe className="size-4" />} title={t('domain.title')}><Button variant="secondary" onClick={() => q.refetch()}>{t('common.retry')}</Button></Section>
  if (!d || !form) return null
  const saved = d.name !== '' && d.hasToken
  const cloud = form.provider === 'cloudflare'
  const keepToken = d.hasToken && d.provider === form.provider
  const dirty = form.provider !== d.provider || form.zoneId !== d.zoneId || form.proxied !== d.proxied || form.wildcard !== d.wildcard || form.adopt || form.name !== d.name || form.token !== '' || form.ipMode !== d.ipMode || form.ip !== d.ip || form.staging !== d.staging
  const progress = d.status.progress
  const busy = issuing || Boolean(progress)
  const days = d.cert ? Math.floor((new Date(d.cert.notAfter).getTime() - Date.now()) / 86_400_000) : 0
  const fmt = (iso: string) => new Date(iso).toLocaleString(lng, { dateStyle: 'medium', timeStyle: 'short' })

  return (
    <Section icon={<Globe className="h-4 w-4" />} title={t('domain.title')} hint={t('domain.hint')}>
      <div className="space-y-4">
        <Field label={t('domain.provider')}>
          {id => <Select id={id} disabled={busy || save.isPending} value={form.provider} onChange={e => {
            const provider = e.target.value as DomainForm['provider']
            setForm(provider === d.provider ? domainForm(d) : {
              provider, name: '', zoneId: '', token: '', proxied: false, adopt: false, wildcard: false, ipMode: 'auto', ip: '', staging: false,
            })
            setError({})
          }}>
            <option value="duckdns">DuckDNS</option>
            <option value="cloudflare">Cloudflare</option>
          </Select>}
        </Field>
        {cloud && <Field label="Zone ID" hint={t('domain.zoneHint')} error={error.zoneId}>
          {id => <Input id={id} value={form.zoneId} autoComplete="off" onChange={e => setForm({ ...form, zoneId: e.target.value, adopt: false })} />}
        </Field>}
        {!cloud && (!saved || d.provider !== form.provider) && (
          <ol className="list-decimal space-y-1 rounded-xl bg-muted/60 p-3.5 pl-8 text-sm text-muted-foreground">
            <li>{t('domain.step1')}</li>
            <li>{t('domain.step2')}</li>
            <li>{t('domain.step3')}</li>
          </ol>
        )}
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label={t('domain.name')} error={error.name}>
            {(id) => (
              <div className="flex items-center gap-2">
                <Input id={id} value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value, adopt: false })} placeholder={cloud ? 'vpn.example.org' : 'myvpn'} autoComplete="off" />
                {!cloud && <span className="shrink-0 text-sm text-muted-foreground">.duckdns.org</span>}
              </div>
            )}
          </Field>
          <Field label={cloud ? 'Cloudflare API Token' : t('domain.token')} hint={keepToken ? t('domain.tokenSaved') : undefined} error={error.token}>
            {(id) => (
              <Input
                id={id}
                type="password"
                autoComplete="off"
                value={form.token}
                onChange={(e) => setForm({ ...form, token: e.target.value })}
                placeholder={keepToken ? '••••••••' : cloud ? '' : 'xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx'}
              />
            )}
          </Field>
        </div>
        {cloud && <>
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="IPv4">
              {id => <Select id={id} value={form.ipMode} onChange={e => setForm({ ...form, ipMode: e.target.value as DomainForm['ipMode'], ip: '' })}>
                <option value="auto">{t('domain.detect')}</option>
                <option value="custom">{t('domain.manual')}</option>
              </Select>}
            </Field>
            {form.ipMode === 'custom' && <Field label="IP" error={error.ip}>
              {id => <Input id={id} value={form.ip} onChange={e => setForm({ ...form, ip: e.target.value })} />}
            </Field>}
          </div>
          {(['wildcard', 'proxied', 'adopt'] as const).map(key => (key !== 'adopt' || error.adopt || form.adopt) && (
            <label key={key} className="flex items-start gap-2 text-sm">
              <input type="checkbox" className="mt-1 accent-primary" checked={form[key]} onChange={e => setForm({ ...form, [key]: e.target.checked })} />
              <span>{t('domain.' + key, { name: form.name || 'vpn.example.org' })}</span>
            </label>
          ))}
        </>}
        {!cloud && d.ipMode === 'custom' && d.ip && <p className="text-xs text-muted-foreground">{t('domain.ipCustomNote', { ip: d.ip })}</p>}
        {error.form && <p className="text-sm text-destructive">{error.form}</p>}
        {(dirty || !saved) && (
          <Button onClick={() => save.mutate()} disabled={busy || issue.isPending || remove.isPending || save.isPending || !form.name}>
            {t('common.save')}
          </Button>
        )}

        {saved && (
          <div className="space-y-3 border-t pt-4">
            <div className="flex flex-wrap items-center gap-2 text-sm">
              <span className="break-all font-mono">{d.domain}</span>
              {d.status.ipError ? (
                <Badge tone="danger">{t('domain.dnsFailed')}</Badge>
              ) : d.status.ipUpdatedAt && !d.status.ipUpdatedAt.startsWith('0001') ? (
                <Badge tone="success">{t('domain.dnsOk', { ip: d.ipMode === 'custom' ? d.ip : d.status.address || t('domain.ipAuto') })}</Badge>
              ) : null}
            </div>
            {d.provider === 'cloudflare' && <div className="space-y-1 text-xs text-muted-foreground">
              {d.status.ipUpdatedAt && !d.status.ipUpdatedAt.startsWith('0001') && <p>{t('domain.lastCheck', { time: fmt(d.status.ipUpdatedAt) })}</p>}
              {d.ipMode === 'auto' && <p>{t('domain.autoCheck')}</p>}
              {(d.wildcard || d.cert?.wildcard) && <p>{t('domain.wildcardScope')}</p>}
              {d.cert && d.cert.wildcard !== d.wildcard && <p className="font-medium text-foreground">{t('domain.reissueNeeded')}</p>}
            </div>}
            {d.status.ipError && <p className="text-xs text-destructive">{d.status.ipError}</p>}

            {d.cert ? (
              <div className="rounded-xl bg-muted/60 p-3.5 text-sm">
                <div className="flex flex-wrap items-center gap-2">
                  {d.cert.active ? <ShieldCheck className="h-4 w-4 text-success" /> : <ShieldOff className="h-4 w-4 text-destructive" />}
                  <span className="break-all font-medium">{t('domain.certFor', { domain: d.cert.wildcard ? [d.cert.domain, '*.' + d.cert.domain].join(', ') : d.cert.domain })}</span>
                  {!d.cert.active && <Badge tone="danger">{t('domain.inactive')}</Badge>}
                  {d.cert.staging && <Badge tone="warning">{t('domain.stagingBadge')}</Badge>}
                </div>
                <div className="mt-1 text-xs text-muted-foreground">
                  {d.cert.active ? t('domain.certUntil', { date: fmt(d.cert.notAfter), days }) : fmt(d.cert.notAfter)} · {d.cert.issuer}
                </div>
              </div>
            ) : (
              <p className="text-sm text-muted-foreground">{t('domain.noCert')}</p>
            )}

            {busy ? (
              <div className="flex items-center gap-2 rounded-xl bg-accent px-3.5 py-2.5 text-sm text-accent-foreground">
                <RefreshCw className="h-4 w-4 animate-spin" />
                {t(`domain.progress_${progress || 'account'}`)}
              </div>
            ) : (
              <div className="space-y-2">
                <Button variant={d.cert ? 'secondary' : 'primary'} size="sm" disabled={save.isPending || remove.isPending || issue.isPending || dirty} onClick={() => issue.mutate()}>
                  <ShieldCheck className="h-4 w-4" />
                  {d.cert ? t('domain.reissue') : t('domain.issue')}
                </Button>
                <p className="text-xs text-muted-foreground">
                  {t('domain.terms')}{' '}
                  <a href={d.terms} target="_blank" rel="noreferrer" className="underline underline-offset-2">
                    Let&apos;s Encrypt
                  </a>
                </p>
              </div>
            )}
            {(issue.isError || remove.isError) && <p role="alert" className="text-sm text-destructive">{t('common.error')}</p>}
            {!busy && d.status.lastError && (
              <p className="text-xs text-destructive">{t('domain.lastError', { error: d.status.lastError, time: fmt(d.status.lastAttempt) })}</p>
            )}

            {d.cert?.active && !d.cert.staging && (
              <div className="space-y-1.5 rounded-lg border p-3.5 text-xs text-muted-foreground">
                <div className="text-sm font-medium text-foreground">{t('domain.usesTitle')}</div>
                <div>✓ {t('domain.usePanel', { domain: d.cert.domain })}</div>
                <div>✓ {t('domain.useInbounds', { domain: d.cert.domain })}</div>
                <div>{d.publicHost === d.cert.domain ? '✓ ' + t('domain.useLinksOn') : '→ ' + t('domain.useLinksOff', { domain: d.cert.domain })}</div>
              </div>
            )}

            {confirmDelete ? (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl bg-destructive-soft p-3 text-sm">
                <span>{t('domain.deleteConfirm')}</span>
                <div className="flex gap-2">
                  <Button variant="secondary" size="sm" onClick={() => setConfirmDelete(false)}>
                    {t('common.cancel')}
                  </Button>
                  <Button variant="danger" size="sm" disabled={busy || issue.isPending || save.isPending || remove.isPending} onClick={() => remove.mutate()}>
                    {t('common.delete')}
                  </Button>
                </div>
              </div>
            ) : (
              <Button variant="ghost" size="sm" onClick={() => setConfirmDelete(true)}>
                {t('domain.remove')}
              </Button>
            )}
          </div>
        )}
      </div>
    </Section>
  )
}

function BackupCard() {
  const { t } = useTranslation()
  const [asking, setAsking] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [done, setDone] = useState(false)

  async function download(password: string) {
    setBusy(true)
    setError('')
    try {
      const res = await fetch(basePath + 'api/system/backup', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ password }),
      })
      if (!res.ok) {
        setError(res.status === 403 ? t('settings.wrongPassword') : res.status === 429 ? t('backup.throttled') : t('common.error'))
        return
      }
      const name = /filename="([^"]+)"/.exec(res.headers.get('Content-Disposition') ?? '')?.[1] ?? 'multiprotocol-backup.tar.gz'
      const url = URL.createObjectURL(await res.blob())
      const a = document.createElement('a')
      a.href = url
      a.download = name
      a.click()
      setTimeout(() => URL.revokeObjectURL(url), 1000)
      setAsking(false)
      setDone(true)
    } catch {
      setError(t('common.error'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Section icon={<Archive className="h-4 w-4" />} title={t('backup.title')} hint={t('backup.hint')}>
      <div className="space-y-3">
        <Button
          variant="secondary"
          onClick={() => {
            setError('')
            setDone(false)
            setAsking(true)
          }}
        >
          <Archive className="h-4 w-4" />
          {t('backup.download')}
        </Button>
        {done && <p className="text-xs text-muted-foreground">{t('backup.done')}</p>}
        <RestoreBackup />
        <p className="text-xs text-muted-foreground">{t('backup.restoreHint')}</p>
      </div>
      <PasswordPrompt
        open={asking}
        title={t('backup.title')}
        text={t('backup.confirm')}
        confirm={t('backup.download')}
        busy={busy}
        error={error || undefined}
        onConfirm={download}
        onClose={() => setAsking(false)}
      />
    </Section>
  )
}

function UpdateCard() {
  const { t, i18n } = useTranslation()
  const lng = i18n.language
  const [started, setStarted] = useState<string | null>(null) // version when an update began
  const q = useQuery({
    queryKey: ['update'],
    queryFn: () => api.update.status(false),
    // The panel restarts during an update: keep asking until it answers.
    refetchInterval: started !== null ? 3000 : false,
    retry: 1,
  })
  const system = useQuery({ queryKey: ['system'], queryFn: api.system })
  const qc = useQueryClient()
  const check = useMutation({
    mutationFn: () => api.update.status(true),
    onSuccess: (d) => qc.setQueryData(['update'], d),
  })
  const [startedAt, setStartedAt] = useState(0)
  const [unconfirmed, setUnconfirmed] = useState(false)
  const [withCores, setWithCores] = useState(false)
  const [doneTo, setDoneTo] = useState<string | null>(null)
  const [result, setResult] = useState<'ok' | 'failed' | null>(null)
  const [, tick] = useState(0)
  // Shown once after the page reloads into the new version.
  const [justUpdated] = useState(() => {
    try {
      const v = sessionStorage.getItem('mp.updated')
      sessionStorage.removeItem('mp.updated')
      return v
    } catch {
      return null
    }
  })
  const start = useMutation({
    mutationFn: (cores: boolean) => api.update.start(cores),
    onMutate: (cores) => {
      setUnconfirmed(false)
      setStartedAt(Date.now())
      setWithCores(cores)
    },
    onSuccess: () => {
      setResult(null)
      setStarted(q.data?.current ?? '')
      q.refetch()
    },
  })

  const d = q.data
  const log = d?.log ?? []
  const last = log.length ? log[log.length - 1] : ''
  const finished = /== .*(done|failed)$/.test(last)
  const busy = started !== null || start.isPending
  useEffect(() => {
    if (!busy) return
    const id = setInterval(() => tick((n) => n + 1), 1000)
    return () => clearInterval(id)
  }, [busy])
  useEffect(() => {
    if (started === null || !d || d.pending) return
    if (d.current !== started) {
      // The new version answered: say so, then load its pages.
      setDoneTo(d.current)
      try {
        sessionStorage.setItem('mp.updated', `${started} → ${d.current}`)
      } catch {
        /* the banner after reload is a nicety */
      }
      const id = setTimeout(() => window.location.reload(), 2500)
      return () => clearTimeout(id)
    }
    if (finished && Date.now() - startedAt > 5000) {
      // Same version: a reinstall, cores only, or a failure.
      setResult(last.endsWith('done') ? 'ok' : 'failed')
      setStarted(null)
    }
  }, [d, started, finished, startedAt, last])

  if (!d)
    return (
      <Section icon={<Download className="h-4 w-4" />} title={t('update.title')}>
        <LoadState query={q} />
      </Section>
    )
  const latest = d.latest?.tag
  const newer = latest && !d.error ? isNewer(latest, d.current) : undefined
  // Stages from the "==> step" lines of this run's log.
  // Until the updater picks the request up, the log is the previous run's.
  const runLog = busy && (start.isPending || d.pending) ? [] : log
  const seen = new Set(runLog.filter((l) => l.startsWith('==> ')).map((l) => l.slice(4).trim()))
  const panelDown = busy && (q.isError || q.failureCount > 0)
  const steps = ['queued', 'download', 'verify', 'install', ...(withCores ? ['cores'] : []), 'restart', 'back'] as const
  const hit = (s: string) =>
    s === 'queued' ? started !== null && !d.pending : s === 'back' ? doneTo !== null : seen.has(s) || (s === 'restart' && panelDown)
  // A later stage implies the earlier ones (an older installer marks fewer).
  const lastHit = steps.reduce((m, s, i) => (hit(s) ? i : m), -1)
  const reached = (s: string) => steps.indexOf(s as (typeof steps)[number]) <= lastHit
  const current = lastHit + 1
  const failedRun = started !== null && finished && last.endsWith('failed')
  const elapsed = startedAt ? Math.round((Date.now() - startedAt) / 1000) : 0
  // "== 2026-11-05T10:00:00+03:00 update started (cores: 0)" … "== … done"
  const lastAt = /^== (\S+)/.exec(log[0] ?? '')?.[1]
  const lastOk = last.endsWith('done')
  const cores = system.data?.localAgent?.cores ?? []

  return (
    <Section
      icon={<Download className="h-4 w-4" />}
      title={t('update.title')}
      actions={
        <Button variant="ghost" size="sm" disabled={check.isPending || busy} onClick={() => check.mutate()}>
          <RefreshCw className={'h-4 w-4 ' + (check.isPending ? 'animate-spin' : '')} />
          {t('update.check')}
        </Button>
      }
    >
      <div className="space-y-4">
        <div className="rounded-xl bg-muted/60 p-3.5">
          <div>
            <div className="flex flex-wrap items-center gap-2">
              <span className="font-mono text-base font-semibold">{d.current}</span>
              {newer ? (
                <Badge tone="accent">{t('update.available', { version: latest })}</Badge>
              ) : newer === false ? (
                <Badge tone="success">{t('update.upToDate')}</Badge>
              ) : !d.error ? <Badge tone="muted">{t('dashboard.versionUnknown')}</Badge> : null}
            </div>
            <div className="mt-0.5 text-xs text-muted-foreground">
              {d.error ? t('update.checkFailed', { error: d.error }) : t('update.source', { repo: d.repo })}
            </div>
          </div>
        </div>

        {unconfirmed && <p role="alert" className="text-sm text-warning">{t('auditFix.unconfirmed')}</p>}
        {check.isError && <p role="alert" className="text-sm text-destructive">{t('common.error')}</p>}
        {result && !busy && (
          <p className={'rounded-xl px-3.5 py-2.5 text-sm ' + (result === 'ok' ? 'bg-success-soft text-success' : 'bg-destructive/10 text-destructive')}>
            {result === 'ok' ? t('update.resultOk') : t('update.failedRun')}
          </p>
        )}
        {justUpdated && !busy && (
          <div className="flex items-center gap-2 rounded-xl bg-success-soft px-3.5 py-2.5 text-sm text-success">
            <Check className="h-4 w-4" />
            {t('update.justUpdated', { versions: justUpdated })}
          </div>
        )}
        {busy ? (
          <div className="space-y-3 rounded-lg border p-3.5">
            <div className="flex items-center justify-between gap-2 text-sm font-medium">
              <span>{doneTo ? t('update.doneTo', { version: doneTo }) : failedRun ? t('update.failedRun') : t('update.running')}</span>
              <span className="tabular-nums text-xs text-muted-foreground">{elapsed} c</span>
            </div>
            <ol className="space-y-1.5">
              {steps.map((s, i) => {
                const ok = reached(s)
                const now = i === current && !failedRun
                return (
                  <li key={s} className={'flex items-center gap-2 text-sm ' + (ok || now ? '' : 'text-muted-foreground')}>
                    {ok ? (
                      <Check className="h-4 w-4 text-success" />
                    ) : now ? (
                      <RefreshCw className="h-4 w-4 animate-spin text-primary" />
                    ) : (
                      <span className="mx-1.5 h-1.5 w-1.5 rounded-full bg-muted-foreground/40" />
                    )}
                    {t(`update.step.${s}`)}
                  </li>
                )
              })}
            </ol>
            {panelDown && !doneTo && <p className="text-xs text-muted-foreground">{t('update.restarting')}</p>}
            {started !== null && !doneTo && elapsed >= 60 && (
              <Button variant="secondary" size="sm" onClick={() => { setStarted(null); setUnconfirmed(true) }}>{t('auditFix.stopWaiting')}</Button>
            )}
            {runLog.length > 0 && (
              <pre className="max-h-40 overflow-auto rounded-lg bg-muted p-2.5 text-[11px] text-foreground">{runLog.filter((l) => !l.startsWith('==> ')).slice(-12).join('\n')}</pre>
            )}
          </div>
        ) : (
          newer && (
            <div className="flex flex-wrap items-center gap-3">
              <Button disabled={!d.supported || start.isPending} onClick={() => start.mutate(false)}>
                <Download className="h-4 w-4" />
                {t('update.updateTo', { version: latest })}
              </Button>
              <a href={d.latest!.url} target="_blank" rel="noreferrer" className="text-sm text-muted-foreground underline-offset-4 hover:text-foreground hover:underline">
                {t('update.whatsNew')}
              </a>
            </div>
          )
        )}

        <div className="flex flex-wrap items-center justify-between gap-3 border-t pt-4">
          <div className="text-sm">
            <div className="font-medium">{t('update.cores')}</div>
            <div className="text-xs text-muted-foreground">
              {cores.length ? cores.map((c) => `${c.name} ${c.version || '—'}`).join(' · ') : '—'}
            </div>
          </div>
          <Button variant="secondary" size="sm" disabled={!d.supported || busy || start.isPending} onClick={() => start.mutate(true)}>
            {t('update.updateCores')}
          </Button>
        </div>

        {!d.supported && <p className="text-xs text-muted-foreground">{t('update.unsupported')}</p>}
        {start.isError && <p className="text-xs text-destructive">{t('common.error')}</p>}

        <details className="text-xs text-muted-foreground">
          <summary className="cursor-pointer select-none">
            {lastAt
              ? t('update.lastRun', {
                  time: new Date(lastAt).toLocaleString(lng, { dateStyle: 'medium', timeStyle: 'short' }),
                  result: finished ? (lastOk ? t('update.ok') : t('update.failed')) : t('update.inProgress'),
                })
              : t('update.noRuns')}
          </summary>
          <div className="mt-2 space-y-2">
            {log.length > 0 && <pre className="max-h-48 overflow-auto rounded-xl bg-muted p-3 text-[11px] text-foreground">{log.join('\n')}</pre>}
            <Button variant="ghost" size="sm" disabled={!d.supported || busy} onClick={() => start.mutate(false)}>
              {t('update.reinstall')}
            </Button>
          </div>
        </details>
      </div>
    </Section>
  )
}

function TelegramCard() {
  const { t, i18n } = useTranslation()
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['telegram'], queryFn: api.telegram.get })
  const [token, setToken] = useState('')
  const [form, setForm] = useState<{ chatId: number; chatName: string; events: string[]; dailyBackup: boolean; control: boolean; backupPassword: string } | null>(null)
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null)
  const d = q.data
  const fail = (e: unknown) => setMsg({ ok: false, text: e instanceof ApiError ? e.message : t('common.error') })
  const save = useMutation({
    mutationFn: () => api.telegram.save({ token, ...form! }),
    onSuccess: (data) => {
      qc.setQueryData(['telegram'], data)
      setToken('')
      setForm(null)
      setMsg({ ok: true, text: t('telegram.saved') })
    },
    onError: fail,
  })
  const find = useMutation({
    mutationFn: () => api.telegram.findChat(token),
    onSuccess: (c) => {
      setForm({ ...form!, chatId: c.id, chatName: c.name })
      setMsg({ ok: true, text: t('telegram.found', { name: c.name }) })
    },
    onError: fail,
  })
  const test = useMutation({ mutationFn: api.telegram.test, onSuccess: () => setMsg({ ok: true, text: t('telegram.testSent') }), onError: fail })
  const backupNow = useMutation({
    mutationFn: api.telegram.backup,
    onSuccess: () => {
      setMsg({ ok: true, text: t('telegram.backupSent') })
    },
    onSettled: () => qc.invalidateQueries({ queryKey: ['telegram'] }),
    onError: fail,
  })
  if (q.isError) return <Section icon={<Send className="size-4" />} title={t('telegram.title')}><Button variant="secondary" onClick={() => q.refetch()}>{t('common.retry')}</Button></Section>
  if (!d) return null
  const busy = save.isPending || find.isPending || test.isPending || backupNow.isPending
  const ready = d.hasToken && !!d.chatId
  const feedback = msg && <p role="status" className={'text-sm break-words ' + (msg.ok ? 'text-success' : 'text-destructive')}>{msg.text}</p>
  const status = (enabled: boolean) => t(enabled ? 'telegram.on' : 'telegram.off')
  if (!form) return (
    <Section icon={<Send />} title={t('telegram.title')} hint={ready ? undefined : t('telegram.hint')}>
      <div className="space-y-3">
        {ready && <>
          <p className="break-all text-sm">{t('telegram.chat')} · <strong>{d.chatName || d.chatId}</strong></p>
          <dl className="grid gap-2 text-sm sm:grid-cols-3">
            {[
              [t('telegram.notices'), `${d.events.length} / ${d.allEvents.length}`],
              [t('telegram.control'), status(d.control)],
              [t('telegram.daily'), status(d.dailyBackup)],
            ].map(([label, value]) => (
              <div key={label} className="flex justify-between gap-2 sm:block">
                <dt className="text-muted-foreground">{label}</dt>
                <dd className="font-medium">{value}</dd>
              </div>
            ))}
          </dl>
          {d.lastBackup && !d.lastBackup.startsWith('0001') && <p className="text-xs text-muted-foreground">
            {t('telegram.lastBackup', { time: new Date(d.lastBackup).toLocaleString(i18n.language, { dateStyle: 'medium', timeStyle: 'short' }) })}
          </p>}
          {d.lastError && <p className="break-words text-xs text-destructive">{d.lastError}</p>}
        </>}
        {feedback}
        <div className="flex flex-wrap gap-2">
          <Button disabled={busy} onClick={() => {
            setMsg(null)
            setForm({ chatId: d.chatId, chatName: d.chatName, events: d.events, dailyBackup: d.dailyBackup, control: d.control, backupPassword: '' })
          }}>{ready ? t('common.edit') : t('telegram.setup')}</Button>
          {ready && <Button variant="secondary" disabled={busy} onClick={() => test.mutate()}>{t('telegram.test')}</Button>}
          {ready && d.hasBackupPassword && <Button variant="ghost" disabled={busy} onClick={() => backupNow.mutate()}>{t('telegram.backupNow')}</Button>}
        </div>
      </div>
    </Section>
  )

  const group = (event: string) => {
    if (event.startsWith('user.')) return 'users'
    if (event.startsWith('auth.')) return 'security'
    if (/^(geo|hop|warp|cert)\./.test(event)) return 'network'
    return 'server'
  }
  const categories = { server: Cpu, users: Users, network: Network, security: ShieldCheck } as const
  const toggle = (e: string) => setForm({ ...form, events: form.events.includes(e) ? form.events.filter((x) => x !== e) : [...form.events, e] })
  return (
    <Section icon={<Send />} title={t('telegram.title')}>
      <div className="space-y-4" inert={busy} onChangeCapture={() => setMsg(null)}>
        {!ready && (
          <ol className="list-decimal space-y-1 rounded-xl bg-muted/60 p-3.5 pl-8 text-sm text-muted-foreground">
            <li>{t('telegram.step1')}</li>
            <li>{t('telegram.step2')}</li>
            <li>{t('telegram.step3')}</li>
          </ol>
        )}
        <div className="grid gap-3 sm:grid-cols-[1fr_auto] sm:items-end">
          <Field label={t('telegram.token')} hint={d.hasToken ? t('domain.tokenSaved') : undefined}>
            {(id) => <Input id={id} type="password" autoComplete="off" value={token} onChange={(e) => setToken(e.target.value)} placeholder={d.hasToken ? '••••••••' : '123456789:AAE…'} />}
          </Field>
          <Button variant="secondary" disabled={find.isPending || (!token && !d.hasToken)} onClick={() => find.mutate()}>
            {t('telegram.findChat')}
          </Button>
        </div>
        <p className="break-words text-sm">
          {t('telegram.chat')}: {form.chatId ? <span className="font-medium">{form.chatName ? `${form.chatName} (${form.chatId})` : form.chatId}</span> : <span className="text-muted-foreground">{t('telegram.noChat')}</span>}
        </p>

        <div className="border-t pt-4">
          <div className="mb-3 flex items-center justify-between text-sm">
            <h3 className="font-medium">{t('telegram.events')}</h3>
            <span className="tabular-nums text-muted-foreground" aria-live="polite">{form.events.length} / {d.allEvents.length}</span>
          </div>
          <div className="grid items-start gap-x-6 gap-y-4 sm:grid-cols-2">
            {Object.entries(categories).map(([key, Icon]) => {
              const events = d.allEvents.filter(e => group(e) === key)
              if (!events.length) return null
              const all = events.every(e => form.events.includes(e))
              const title = t(`telegram.${key}`)
              return (
                <fieldset key={key} className="min-w-0" aria-label={title}>
                  <div className="mb-1 flex items-center justify-between gap-2 rounded-lg bg-muted/70 px-2.5 py-1">
                    <span className="flex items-center gap-2 text-sm font-medium"><Icon className="size-4 shrink-0 text-primary" />{title}</span>
                    <button type="button" className="shrink-0 rounded px-1 py-1 text-xs font-medium text-primary hover:underline"
                      onClick={() => setForm({ ...form, events: all
                        ? form.events.filter(e => !events.includes(e))
                        : [...new Set([...form.events, ...events])] })}>
                      {t(all ? 'telegram.clear' : 'telegram.selectAll')}
                    </button>
                  </div>
                  {events.map(e => (
                    <label key={e} className="flex cursor-pointer items-start gap-2.5 rounded-lg px-2.5 py-2 text-sm hover:bg-muted/50">
                      <span className="relative mt-0.5 size-4 shrink-0">
                        <input type="checkbox" className="peer block size-4 cursor-pointer appearance-none rounded-[5px] border border-muted-foreground/60 checked:border-primary checked:bg-primary focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 forced-colors:appearance-auto"
                          checked={form.events.includes(e)} onChange={() => toggle(e)} />
                        <Check aria-hidden className="pointer-events-none absolute inset-0 hidden size-4 p-0.5 text-primary-foreground peer-checked:block forced-colors:invisible" strokeWidth={3} />
                      </span>
                      <span>
                        {t(`telegram.ev.${e.replace('.', '_')}`)}
                        {e === 'user.device' && <span className="block text-xs text-muted-foreground">{t('telegram.deviceLimit')}</span>}
                      </span>
                    </label>
                  ))}
                </fieldset>
              )
            })}
          </div>
        </div>
        {(['control', 'dailyBackup'] as const).map(key => (
          <div key={key} className="flex items-start justify-between gap-4 border-t pt-4">
            <div className="text-sm">
              <p className="font-medium">{t(`telegram.${key}`)}</p>
              <p className="mt-1 text-xs text-muted-foreground">{t(`telegram.${key}Hint`)}</p>
            </div>
            <Switch label={t(`telegram.${key}`)} checked={form[key]} onChange={value => setForm({ ...form, [key]: value })} />
          </div>
        ))}
        <Field label={t('telegram.backupPassword')} hint={d.hasBackupPassword ? t('telegram.backupPasswordSaved') : t('telegram.backupPasswordHint')}>
          {(id) => <Input id={id} type="password" autoComplete="new-password" value={form.backupPassword} onChange={(e) => setForm({ ...form, backupPassword: e.target.value })} />}
        </Field>
        {feedback}
        <div className="flex flex-wrap gap-2">
          <Button disabled={busy} onClick={() => save.mutate()}>{t('common.save')}</Button>
          <Button variant="secondary" disabled={busy} onClick={() => {
            setToken('')
            setForm(null)
            setMsg(null)
          }}>{t('common.cancel')}</Button>
        </div>
      </div>
    </Section>
  )
}

// CoresAutoCard — ночная проверка и установка новых версий ядер.
export function CoresAutoCard() {
  const { t, i18n } = useTranslation()
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['cores-auto'], queryFn: api.update.coresAuto, refetchInterval: 30_000 })
  const save = useMutation({
    mutationFn: (v: { enabled: boolean; hour: number }) => api.update.saveCoresAuto(v.enabled, v.hour),
    onSuccess: (d) => qc.setQueryData(['cores-auto'], d),
  })
  const s = q.data?.settings
  const last = s?.lastCheck && !s.lastCheck.startsWith('0001') ? new Date(s.lastCheck).toLocaleString(i18n.language) : ''
  const clock = q.data?.clock
  // Смещения от UTC в минутах: сервера и браузера.
  const browserOffset = -new Date().getTimezoneOffset()
  const sameZone = !clock || clock.offset === browserOffset
  const utc = (m: number) => 'UTC' + (m >= 0 ? '+' : '−') + Math.floor(Math.abs(m) / 60) + (Math.abs(m) % 60 ? ':' + String(Math.abs(m) % 60).padStart(2, '0') : '')
  // Час сервера h — сколько это на часах у админа.
  const localHour = (h: number) => {
    const m = (((h * 60 - (clock?.offset ?? 0) + browserOffset) % 1440) + 1440) % 1440
    return String(Math.floor(m / 60)).padStart(2, '0') + ':' + String(m % 60).padStart(2, '0')
  }
  return (
    <Section icon={<RefreshCw className="h-4 w-4" />} title={t('update.autoTitle')} hint={t('update.autoHint')}>
      {!q.data ? (
        <LoadState query={q} />
      ) : !q.data.supported || !s ? (
        <p className="text-sm text-muted-foreground">{t('update.autoUnsupported')}</p>
      ) : (
        <div className="space-y-3">
          <div className="flex items-center justify-between gap-3">
            <span className="text-sm">{t('update.autoOn')}</span>
            <Switch label={t('update.autoOn')} checked={s.enabled} disabled={save.isPending} onChange={(v) => save.mutate({ enabled: v, hour: s.hour })} />
          </div>
          {s.enabled && (
            <Field label={t('update.autoHour')}>
              {(id) => (
                <Select id={id} value={s.hour} disabled={save.isPending} onChange={(e) => save.mutate({ enabled: true, hour: Number(e.target.value) })}>
                {Array.from({ length: 24 }, (_, h) => (
                  <option key={h} value={h}>
                    {String(h).padStart(2, '0')}:00
                    {!sameZone && ' ' + t('update.autoYours', { time: localHour(h) })}
                  </option>
                ))}
                </Select>
              )}
            </Field>
          )}
          {save.isError && <p role="alert" className="text-sm text-destructive">{t('common.error')}</p>}
          {clock && (
            <p className="text-sm">
              {t('update.autoClock', { time: clock.time, zone: utc(clock.offset) })}
              {!sameZone && <span className="text-muted-foreground"> · {t('update.autoBrowser', { zone: utc(browserOffset) })}</span>}
            </p>
          )}
          <p className="text-xs text-muted-foreground">
            {last ? t('update.autoLast', { time: last }) : t('update.autoNever')}
            {s.lastError ? ` — ${s.lastError}` : ''}
          </p>
        </div>
      )}
    </Section>
  )
}

// SubscriptionCard — что подписка сообщает приложению: имя профиля,
// как часто обновляться, объявление и ссылка на поддержку.
function SubscriptionCard() {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['sub-settings'], queryFn: extras.subSettings })
  const [form, setForm] = useState<SubSettings | null>(null)
  const s = form ?? q.data
  const save = useMutation({
    mutationFn: () => extras.saveSubSettings(s!),
    onSuccess: (d) => {
      qc.setQueryData(['sub-settings'], d)
      setForm(null)
    },
  })
  const err = save.error instanceof ApiError ? (save.error.field ? `${save.error.field}: ${save.error.message}` : save.error.message) : save.error ? t('common.error') : ''
  const set = <K extends keyof SubSettings>(k: K, v: SubSettings[K]) => setForm({ ...s!, [k]: v })
  return (
    <Section icon={<Send className="h-4 w-4" />} title={t('subSettings.title')} hint={t('subSettings.hint')}>
      {!s ? (
        <LoadState query={q} />
      ) : (
        <form
          className="space-y-4"
          onSubmit={(e) => {
            e.preventDefault()
            save.mutate()
          }}
        >
          <div className="grid gap-4 sm:grid-cols-[1fr_9rem]">
            <Field label={t('subSettings.name')} hint={t('subSettings.nameHint')}>
              {(id) => <Input id={id} value={s.title} maxLength={60} placeholder="{name}" onChange={(e) => set('title', e.target.value)} />}
            </Field>
            <Field label={t('subSettings.interval')}>
              {(id) => (
                <Select id={id} value={s.interval} onChange={(e) => set('interval', Number(e.target.value))}>
                  {[1, 3, 6, 12, 24, 48].map((h) => (
                    <option key={h} value={h}>
                      {t('subSettings.hours', { count: h })}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
          </div>
          <Field label={t('subSettings.announce')} hint={t('subSettings.announceHint')}>
            {(id) => <Input id={id} value={s.announce} maxLength={200} onChange={(e) => set('announce', e.target.value)} />}
          </Field>
          <Field label={t('subSettings.support')} hint={t('subSettings.supportHint')}>
            {(id) => <Input id={id} value={s.supportUrl} maxLength={200} placeholder="https://t.me/…" onChange={(e) => set('supportUrl', e.target.value)} />}
          </Field>
          {err && <p className="text-sm text-destructive">{err}</p>}
          {form && (
            <div className="flex justify-end gap-2">
              <Button type="button" variant="secondary" onClick={() => setForm(null)}>
                {t('common.cancel')}
              </Button>
              <Button type="submit" disabled={save.isPending}>
                {t('common.save')}
              </Button>
            </div>
          )}
        </form>
      )}
    </Section>
  )
}

const coreTitles: Record<string, string> = { xray: 'Xray', hysteria: 'Hysteria2', singbox: 'sing-box' }

// CoreVersionsCard — выбор версии каждого ядра, как в 3x-ui. Не последняя
// версия закрепляется: ночное автообновление её не трогает.
function CoreVersionsCard() {
  const { t, i18n } = useTranslation()
  type Target = { core: string; version: string }
  const [waiting, setWaiting] = useState<Target | null>(null)
  const [unconfirmed, setUnconfirmed] = useState<Target | null>(null)
  const q = useQuery({ queryKey: ['core-versions'], queryFn: coreVersions.list, refetchInterval: waiting ? 5_000 : false, retry: 1 })
  const [picked, setPicked] = useState<Record<string, string>>({})
  const install = useMutation({
    mutationFn: (v: Target) => coreVersions.install(v.core, v.version),
    onSuccess: (_, v) => { setUnconfirmed(null); setWaiting(v) },
  })
  const cores = q.data?.cores ?? []
  // Ждём, пока ядро станет нужной версии (панель за это время перезапустится).
  const target = waiting ?? unconfirmed
  const done = target && q.isSuccess && cores.some((c) =>
    c.core === target.core && (target.version === 'latest'
      ? !!c.latest && !c.pinned && c.current === c.latest
      : c.current === target.version))
  useEffect(() => {
    if (!waiting && !done) return
    const id = setTimeout(() => {
      setWaiting(null)
      setUnconfirmed(done ? null : waiting)
    }, done ? 4000 : 5 * 60_000)
    return () => clearTimeout(id)
  }, [done, waiting])
  const err = install.error instanceof ApiError ? install.error.message : install.error ? t('common.error') : ''
  const date = (s: string) => new Date(s).toLocaleDateString(i18n.language, { day: 'numeric', month: 'short', year: 'numeric' })

  return (
    <Section icon={<Cpu className="h-4 w-4" />} title={t('coreVersions.title')} hint={t('coreVersions.hint')}>
      {waiting && !done && (
        <Button size="sm" variant="secondary" onClick={() => { setWaiting(null); setUnconfirmed(waiting) }}>{t('auditFix.stopWaiting')}</Button>
      )}
      {unconfirmed && !done && (
        <div role="alert" className="mb-3 text-sm text-warning">
          {t('auditFix.unconfirmed')} <Button size="sm" variant="secondary" disabled={q.isFetching} onClick={() => q.refetch()}>{t('common.retry')}</Button>
        </div>
      )}
      {!q.data ? (
        <LoadState query={q} />
      ) : !q.data.supported ? (
        <p className="text-sm text-muted-foreground">{t('update.autoUnsupported')}</p>
      ) : (
        <div className="space-y-3">
          {cores.map((c) => {
            const value = picked[c.core] ?? c.pinned ?? c.current
            const choice = c.versions.find((v) => v.version === value)
            const busy = waiting?.core === c.core && !done
            return (
              <div key={c.core} className="rounded-xl bg-muted/60 p-3.5">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-medium">{coreTitles[c.core] ?? c.core}</span>
                  <span className="font-mono text-sm">{c.current}</span>
                  {!c.error && isNewer(c.latest, c.current) === false && <Badge tone="success">{t('coreVersions.latest')}</Badge>}
                  {!c.error && isNewer(c.latest, c.current) === undefined && <Badge tone="muted">{t('dashboard.versionUnknown')}</Badge>}
                  {c.pinned && <Badge tone="warning">{t('coreVersions.pinned')}</Badge>}
                </div>
                {c.error && <p className="mt-1 text-xs text-destructive">{c.error}</p>}
                {c.versions.length > 0 && (
                  <div className="mt-2.5 flex flex-wrap items-center gap-2">
                    <Select aria-label={t('coreVersions.selectVersion', { name: coreTitles[c.core] ?? c.core })} value={value} disabled={busy} onChange={(e) => setPicked({ ...picked, [c.core]: e.target.value })} className="max-w-full sm:w-auto sm:min-w-56">
                      {!c.versions.some((v) => v.version === c.current) && <option value={c.current}>{c.current}</option>}
                      {c.versions.map((v) => (
                        <option key={v.version} value={v.version}>
                          {v.version} · {date(v.published)}
                          {v.recommended ? ` · ${t('coreVersions.recommended')}` : ''}
                          {v.version === c.current ? ` · ${t('coreVersions.installed')}` : ''}
                        </option>
                      ))}
                    </Select>
                    <Button
                      size="sm"
                      variant="secondary"
                      disabled={!!waiting || install.isPending || value === c.current}
                      onClick={() => install.mutate({ core: c.core, version: value })}
                    >
                      {busy ? t('coreVersions.installing') : t('coreVersions.install')}
                    </Button>
                    {c.pinned && (
                      <Button size="sm" variant="ghost" disabled={!!waiting || install.isPending} onClick={() => install.mutate({ core: c.core, version: 'latest' })}>
                        {t('coreVersions.toLatest')}
                      </Button>
                    )}
                  </div>
                )}
                {choice?.note && <p className="mt-2 text-xs text-muted-foreground">{t(`coreVersions.${choice.note}`)}</p>}
                {busy && <p className="mt-2 text-xs text-muted-foreground">{t('coreVersions.wait')}</p>}
                {done && target?.core === c.core && <p className="mt-2 text-xs text-success">{t('coreVersions.done', { version: c.current })}</p>}
              </div>
            )
          })}
          {err && <p className="text-sm text-destructive">{err}</p>}
          <p className="text-xs text-muted-foreground">{t('coreVersions.footer')}</p>
        </div>
      )}
    </Section>
  )
}
