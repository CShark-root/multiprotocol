import { useEffect, useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { ArrowLeft, ArchiveRestore } from 'lucide-react'
import { basePath } from '@/lib/api'
import { Button, Field, Input } from './ui'

export function SetupMigration({ back }: { back: () => void }) {
  const { t } = useTranslation()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [target, setTarget] = useState('')
  const [ready, setReady] = useState(false)
  useEffect(() => {
    if (!target || ready || new URL(target).origin !== location.origin) return
    let active = true
    let tries = 0
    const timer = window.setInterval(async () => {
      if (++tries >= 30) window.clearInterval(timer)
      try {
        const res = await fetch(target + 'api/auth/state', { cache: 'no-store', redirect: 'error' })
        if (res.ok && (await res.json()).setupRequired === false && active) setReady(true)
      } catch {
        // The service is restarting.
      }
    }, 2000)
    return () => { active = false; window.clearInterval(timer) }
  }, [target, ready])

  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    if (busy) return
    const form = new FormData(e.currentTarget)
    const file = form.get('archive')
    if (!(file instanceof File) || !file.size || file.size > 64 * 1024 * 1024) {
      setError(t('backup.size'))
      return
    }
    const body = new FormData()
    body.append('credentials', JSON.stringify({
      code: form.get('code'), archivePassword: form.get('archivePassword'),
      originalAddress: form.has('original'), confirmed: form.has('confirmed'),
    }))
    body.append('archive', file)
    setBusy(true)
    setError('')
    try {
      const res = await fetch(basePath + 'api/auth/migrate', {
        method: 'POST', headers: { 'X-Panel-Restore': '1' }, body, redirect: 'error',
      })
      const data = await res.json().catch(() => null)
      if (res.status !== 202) {
        const messages: Record<string, string> = {
          invalid_setup_code: t('wizard.badCode'), invalid_archive: t('wizard.badFile'),
          address_unavailable: t('wizard.badAddress'), archive_password: t('backup.badArchivePassword'),
          archive_size: t('backup.size'), rate_limited: t('backup.throttled'), busy: t('wizard.busy'),
        }
        setError(messages[data?.error?.code] ?? t('common.error'))
        return
      }
      const url = new URL(location.origin)
      url.port = data.port
      url.pathname = '/' + data.basePath + '/'
      setTarget(url.href)
    } catch {
      setError(t('wizard.interrupted'))
    } finally {
      setBusy(false)
    }
  }

  if (target) return (
    <div className="space-y-4 text-sm">
      <p role="status">{ready ? t('wizard.ready') : t('wizard.queued')}</p>
      <p className="text-muted-foreground">{t('wizard.signIn')}</p>
      <a className="block wrap-anywhere font-mono text-xs underline" href={target} referrerPolicy="no-referrer">{target}</a>
      <Button className="w-full" onClick={() => location.assign(target)}>{t('wizard.login')}</Button>
    </div>
  )

  return (
    <form onSubmit={submit}>
      <fieldset className="min-w-0 space-y-4 text-sm" disabled={busy}>
        <Field label={t('wizard.code')} hint={t('wizard.codeHint')}>
          {id => <Input id={id} name="code" type="password" autoComplete="off" required />}
        </Field>
        <Field label={t('wizard.file')} hint={t('wizard.fileHint')}>
          {id => <input id={id} type="file" name="archive" required className="w-full min-w-0 rounded-xl border p-2 text-xs file:mr-2 file:cursor-pointer file:rounded-lg file:bg-muted file:p-2" />}
        </Field>
        <Field label={t('wizard.password')} hint={t('wizard.passwordHint')}>
          {id => <Input id={id} name="archivePassword" type="password" autoComplete="off" />}
        </Field>
        <label className="flex items-start gap-2">
          <input type="checkbox" className="mt-1 shrink-0" name="original" />
          <span>{t('wizard.original')}<span className="mt-1 block text-xs text-muted-foreground">{t('wizard.addressHint')}</span></span>
        </label>
        <label className="flex items-start gap-2 rounded-xl bg-warning-soft p-3">
          <input type="checkbox" name="confirmed" required className="mt-1 shrink-0" />
          {t('wizard.confirm')}
        </label>
        {error && <p role="alert" className="text-destructive">{error}</p>}
        <Button type="submit" className="w-full"><ArchiveRestore className="size-4" />{busy ? t('wizard.busy') : t('wizard.restore')}</Button>
        <Button type="button" className="w-full" variant="ghost" onClick={back}><ArrowLeft className="size-4" />{t('wizard.back')}</Button>
      </fieldset>
    </form>
  )
}
