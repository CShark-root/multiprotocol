import { useState, type FormEvent, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { useNavigate } from '@tanstack/react-router'
import { useQueryClient } from '@tanstack/react-query'
import { ArrowLeft, ArrowRight, ArchiveRestore, Shield, SlidersHorizontal } from 'lucide-react'
import { getTheme, setLanguage, setTheme, type Theme } from '@/lib/prefs'
import { SetupMigration } from '@/components/SetupMigration'
import { ApiError, api, type Admin, type AuthState } from '@/lib/api'
import { Button, Card, Field, Input } from '@/components/ui'

function AuthLayout({ title, text, children }: { title: string; text: string; children: ReactNode }) {
  return (
    <div className="flex min-h-dvh items-center justify-center px-4 py-10">
      <div className="w-full max-w-sm">
        <div className="mb-6 flex flex-col items-center text-center">
          <div className="mb-4 flex h-12 w-12 items-center justify-center rounded-2xl bg-primary text-primary-foreground">
            <Shield className="h-5 w-5" />
          </div>
          <h1 className="text-2xl font-semibold tracking-tight">{title}</h1>
          <p className="mt-1.5 text-sm text-muted-foreground">{text}</p>
        </div>
        <Card className="p-6">{children}</Card>
      </div>
    </div>
  )
}

function useSignedIn() {
  const qc = useQueryClient()
  const navigate = useNavigate()
  return (admin: Admin, to: '/' | '/inbounds' | '/settings' = '/') => {
    qc.setQueryData<AuthState>(['auth', 'state'], { setupRequired: false, authenticated: true, admin })
    navigate({ to })
  }
}

export function SetupPage() {
  const { t, i18n } = useTranslation()
  const qc = useQueryClient()
  const available = qc.getQueryData<AuthState>(['auth', 'state'])?.migrationAvailable
  const [step, setStep] = useState<'start' | 'admin' | 'finish' | 'migrate'>('start')
  const [theme, chooseTheme] = useState<Theme>(getTheme)
  const [destination, setDestination] = useState<'/' | '/inbounds' | '/settings'>('/')
  const signedIn = useSignedIn()
  const [username, setUsername] = useState('admin')
  const [password, setPassword] = useState('')
  const [repeat, setRepeat] = useState('')
  const [errors, setErrors] = useState<Record<string, string>>({})
  const [busy, setBusy] = useState(false)

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (!/^[A-Za-z0-9_.-]{3,32}$/.test(username)) {
      setErrors({ username: t('auth.usernameHint') })
      return
    }
    if ([...password].length < 10 || [...password].length > 128) {
      setErrors({ password: t('wizard.passwordLength') })
      return
    }
    if (password !== repeat) {
      setErrors({ repeat: t('auth.passwordMismatch') })
      return
    }
    if (step === 'admin') {
      setErrors({})
      setStep('finish')
      return
    }
    setBusy(true)
    setErrors({})
    try {
      const { admin } = await api.setup(username, password)
      if (destination === '/settings') {
        try { localStorage.setItem('settings.tab', 'security') } catch { /* Private browsing. */ }
      }
      signedIn(admin, destination)
    } catch (err) {
      const field = err instanceof ApiError && err.field ? err.field : 'form'
      setStep('admin')
      setErrors({ [field]: err instanceof ApiError ? err.message : t('common.error') })
    } finally {
      setBusy(false)
    }
  }

  if (step === 'start') return (
    <AuthLayout title={t('auth.setupTitle')} text={t('wizard.intro')}>
      <div className="space-y-4">
        <div className="flex gap-2">
          {(['ru', 'en'] as const).map(lang => (
            <Button key={lang} size="sm" className="flex-1" variant={lang === i18n.language ? 'secondary' : 'ghost'}
              aria-pressed={lang === i18n.language} onClick={() => { setLanguage(lang); void i18n.changeLanguage(lang) }}>
              {lang === 'ru' ? 'Русский' : 'English'}
            </Button>
          ))}
        </div>
        <Button className="w-full" onClick={() => setStep('admin')}><SlidersHorizontal className="size-4" />{t('wizard.new')}</Button>
        <Button className="w-full" variant="secondary" disabled={!available} onClick={() => setStep('migrate')}>
          <ArchiveRestore className="size-4" />{t('wizard.import')}
        </Button>
        {!available && <p className="text-xs text-muted-foreground">{t('wizard.disabled')}</p>}
      </div>
    </AuthLayout>
  )
  if (step === 'migrate') return (
    <AuthLayout title={t('wizard.import')} text={t('wizard.migration')}>
      <SetupMigration back={() => setStep('start')} />
    </AuthLayout>
  )
  if (step === 'finish') return (
    <AuthLayout title={t('wizard.finish')} text={t('wizard.review', { name: username })}>
      <form className="space-y-5" onSubmit={submit}>
        <fieldset disabled={busy}>
          <legend className="mb-2 text-sm font-medium">{t('wizard.theme')}</legend>
          <div className="flex flex-wrap gap-1">
            {(['system', 'light', 'dark'] as const).map(v => (
              <Button key={v} type="button" size="sm" variant={theme === v ? 'primary' : 'secondary'} aria-pressed={v === theme}
                onClick={() => { chooseTheme(v); setTheme(v) }}>{t(`nav.theme.${v}`)}</Button>
            ))}
          </div>
        </fieldset>
        <fieldset disabled={busy} className="space-y-2">
          <legend className="mb-2 text-sm font-medium">{t('wizard.open')}</legend>
          {([['/', 'nav.dashboard'], ['/inbounds', 'nav.inbounds'], ['/settings', 'wizard.security']] as const).map(([url, label]) => (
            <label key={url} className="flex cursor-pointer items-center gap-2 rounded-xl border p-3 text-sm">
              <input type="radio" name="destination" checked={destination === url} onChange={() => setDestination(url)} />{t(label)}
            </label>
          ))}
        </fieldset>
        <Button type="submit" className="w-full" disabled={busy}>{t('auth.create')}</Button>
        <Button type="button" variant="ghost" className="w-full" disabled={busy} onClick={() => setStep('admin')}><ArrowLeft className="size-4" />{t('wizard.back')}</Button>
      </form>
    </AuthLayout>
  )
  return (
    <AuthLayout title={t('wizard.admin')} text={t('auth.setupText')}>
      <form onSubmit={submit} className="space-y-4">
        <Field label={t('auth.username')} hint={t('auth.usernameHint')} error={errors.username}>
          {(id) => <Input id={id} value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" required />}
        </Field>
        <Field label={t('auth.password')} hint={t('auth.passwordHint')} error={errors.password}>
          {(id) => (
            <Input id={id} type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" minLength={10} required />
          )}
        </Field>
        <Field label={t('auth.passwordRepeat')} error={errors.repeat}>
          {(id) => <Input id={id} type="password" value={repeat} onChange={(e) => setRepeat(e.target.value)} autoComplete="new-password" required />}
        </Field>
        {errors.form && <p className="text-sm text-destructive">{errors.form}</p>}
        <Button type="submit" className="w-full" disabled={busy}>
          {t('wizard.next')}<ArrowRight className="size-4" />
        </Button>
        <Button type="button" variant="ghost" className="w-full" onClick={() => setStep('start')}><ArrowLeft className="size-4" />{t('wizard.back')}</Button>
      </form>
    </AuthLayout>
  )
}

export function LoginPage() {
  const { t } = useTranslation()
  const signedIn = useSignedIn()
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [code, setCode] = useState('')
  const [needCode, setNeedCode] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      const { admin } = await api.login(username, password, needCode ? code : undefined)
      signedIn(admin)
    } catch (err) {
      if (err instanceof ApiError && err.code === 'totp_required') setNeedCode(true)
      else if (err instanceof ApiError && err.code === 'invalid_totp') setError(t('auth.invalidCode'))
      else if (err instanceof ApiError && err.status === 429) setError(t('auth.rateLimited'))
      else if (err instanceof ApiError && err.status === 401) setError(t('auth.invalid'))
      else setError(t('common.error'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <AuthLayout title={t('auth.loginTitle')} text={t('auth.loginText')}>
      <form onSubmit={submit} className="space-y-4">
        <Field label={t('auth.username')}>
          {(id) => <Input id={id} value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" autoFocus required />}
        </Field>
        <Field label={t('auth.password')}>
          {(id) => <Input id={id} type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" required />}
        </Field>
        {needCode && (
          <Field label={t('auth.code')} hint={t('auth.codeHint')}>
            {(id) => (
              <Input
                id={id}
                value={code}
                onChange={(e) => setCode(e.target.value.replace(/\D/g, '').slice(0, 6))}
                inputMode="numeric"
                autoComplete="one-time-code"
                autoFocus
                className="text-center font-mono text-lg tracking-[0.4em]"
                required
              />
            )}
          </Field>
        )}
        {error && <p className="text-sm text-destructive">{error}</p>}
        <Button type="submit" className="w-full" disabled={busy}>
          {t('auth.signIn')}
        </Button>
      </form>
    </AuthLayout>
  )
}
