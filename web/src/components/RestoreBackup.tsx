import { useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { useQuery } from '@tanstack/react-query'
import { ArchiveRestore } from 'lucide-react'
import { api, basePath } from '@/lib/api'
import { Button, Dialog, Field, Input } from '@/components/ui'

export function RestoreBackup() {
  const { t, i18n } = useTranslation()
  const { data } = useQuery({ queryKey: ['restore-status'], queryFn: api.restoreStatus, staleTime: 0 })
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const [queued, setQueued] = useState(false)
  const [error, setError] = useState('')
  const [encrypted, setEncrypted] = useState(false)

  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    const form = new FormData(e.currentTarget)
    const file = form.get('archive')
    if (!(file instanceof File) || !file.size || file.size > 64 * 1024 * 1024) {
      setError(t('backup.size'))
      return
    }
    const body = new FormData()
    body.append('credentials', JSON.stringify({
      password: form.get('password'), code: form.get('code') ?? '',
      archivePassword: form.get('archivePassword') ?? '', confirmed: form.has('confirmed'),
    }))
    body.append('archive', file)
    setBusy(true)
    setError('')
    try {
      const res = await fetch(basePath + 'api/system/restore', {
        method: 'POST', headers: { 'X-Panel-Restore': '1' }, body, redirect: 'error',
      })
      if (res.status !== 202) {
        const code = (await res.json().catch(() => null))?.error?.code
        const messages: Record<string, string> = {
          wrong_password: t('settings.wrongPassword'), invalid_totp: t('backup.badCode'),
          archive_password: t('backup.badArchivePassword'), unknown_archive: t('backup.untrusted'),
          invalid_archive: t('backup.untrusted'), rate_limited: t('backup.throttled'),
          archive_size: t('backup.size'), busy: t('backup.busy'),
        }
        setError(messages[code] ?? t('backup.failed'))
        return
      }
      setQueued(true)
      setOpen(false)
    } catch {
      setError(t('backup.uncertain'))
    } finally {
      setBusy(false)
    }
  }

  if (!data) return null
  return (
    <div className="space-y-2 border-t pt-3">
      {queued ? (
        <p role="status" className="text-sm">{t('backup.queued')}</p>
      ) : (
        <>
          <Button variant="secondary" disabled={!data.enabled} onClick={() => { setOpen(true); setEncrypted(false); setError('') }}>
            <ArchiveRestore className="h-4 w-4" />
            {t('backup.restore')}
          </Button>
          <p className="text-xs text-muted-foreground">{t(data.enabled ? 'backup.local' : 'backup.disabled')}</p>
          {data.at > 0 && (
            <p className="text-xs text-muted-foreground">
              {t(data.status === 'ok' ? 'backup.lastOk' : 'backup.lastFailed', {
                time: new Date(data.at * 1000).toLocaleString(i18n.language),
              })}
            </p>
          )}
        </>
      )}
      <Dialog open={open} onClose={() => !busy && setOpen(false)} title={t('backup.restore')} description={t('backup.warning')}>
        <form className="space-y-4" onSubmit={submit}>
          <Field label={t('backup.file')} hint={t('backup.local')}>
            {(id) => (
              <input id={id} type="file" name="archive" required accept=".tar.gz,.gz,.mpbk" disabled={busy}
                className="block w-full text-sm file:mr-3 file:rounded-md file:bg-secondary file:px-3 file:py-2 file:text-secondary-foreground"
                onChange={(e) => { setEncrypted(/\.mpbk$/i.test(e.target.files?.[0]?.name ?? '')); setError('') }} />
            )}
          </Field>
          {encrypted && (
            <Field label={t('backup.archivePassword')}>
              {(id) => <Input id={id} name="archivePassword" type="password" autoComplete="off" required />}
            </Field>
          )}
          <Field label={t('settings.currentPassword')}>
            {(id) => <Input id={id} name="password" type="password" autoComplete="current-password" required />}
          </Field>
          {data.totp && (
            <Field label={t('backup.code')}>
              {(id) => <Input id={id} name="code" inputMode="numeric" pattern="[0-9]{6}" autoComplete="one-time-code" required />}
            </Field>
          )}
          <label className="flex items-start gap-2 text-sm">
            <input className="mt-1" type="checkbox" name="confirmed" required />
            {t('backup.overwrite')}
          </label>
          {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
          <div className="flex flex-wrap justify-end gap-2">
            <Button type="button" variant="secondary" disabled={busy} onClick={() => setOpen(false)}>{t('common.cancel')}</Button>
            <Button type="submit" variant="danger" disabled={busy}>{t(busy ? 'backup.busy' : 'backup.apply')}</Button>
          </div>
        </form>
      </Dialog>
    </div>
  )
}
