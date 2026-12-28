import { useState, type FormEvent } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { KeyRound, Webhook as HookIcon } from 'lucide-react'
import { ApiError, basePath, request } from '@/lib/api'
import { Button, Dialog, Field, Input, Section } from './ui'
import { CopyButton } from './share'

type Token = { id: number; name: string; scopes: string[]; cidr: string; expiresAt: string | null; lastUsedAt: string | null }
type Hook = { id: number; name: string; host: string; events: string[]; lastAttemptAt: string | null; lastStatus: number; pending: number }
type Usage = { tokenId: number; at: string; ip: string; method: string; path: string; status: number }
type Data = { tokens: Token[]; webhooks: Hook[]; usage: Usage[] }
type Kind = 'tokens' | 'webhooks'
type Task = { kind: Kind; remove?: Token | Hook }
const scopes = ['users:read', 'users:write', 'users:links', 'users:delete']
const events = ['user.created', 'user.updated', 'user.deleted', 'user.limited', 'user.throttled', 'user.expired', 'user.restored', 'user.device', 'core.down', 'core.up', 'node.down', 'node.up']
const label = (id: string) => 'integrations.' + (id.startsWith('node.') ? id.replace('.', '_') : id.split(/[.:]/)[1])
const apiURL = new URL(basePath + 'api/v1/', window.location.origin).href

export function Integrations() {
  const { t, i18n } = useTranslation()
  const date = (value: string) => new Date(value).toLocaleString(i18n.language)
  const [task, setTask] = useState<Task>()
  const q = useQuery({ queryKey: ['integrations'], queryFn: ({signal}) => request<Data>('GET','integrations',undefined,signal), refetchInterval: 30000, gcTime: 0 })
  const { tokens = [], webhooks = [], usage = [] } = q.data ?? {}
  if (q.isPending) return <p role="status">{t('common.loading')}</p>
  return <>
    {q.isError && <p role="alert" className="text-sm text-destructive">{t('common.error')} <Button variant="secondary" size="sm" onClick={()=>void q.refetch()}>{t('common.retry')}</Button></p>}
    <Section icon={<KeyRound size={20}/>} title={t('integrations.tokens')} hint={t('integrations.hint')}>
      <Button className="mb-3" size="sm" onClick={()=>setTask({kind:'tokens'})}>{t('integrations.newToken')}</Button>
      <details className="mb-3 text-sm">
        <summary className="cursor-pointer text-primary">{t('integrations.baseURL')}</summary>
        <div className="mt-2 flex items-center gap-2"><code className="min-w-0 flex-1 select-all break-all">{apiURL}</code><CopyButton text={apiURL}/></div>
        <p className="text-xs text-muted-foreground">{t('integrations.secretPath')}</p>
      </details>
      {!tokens.length && q.data && <p className="text-sm text-muted-foreground">{t('integrations.emptyTokens')}</p>}
      {tokens.map(token=><div key={token.id} className="flex items-start gap-2 border-t py-3 text-sm">
        <div className="min-w-0 flex-1 space-y-1 break-words">
          <strong>{token.name}</strong> {token.cidr && <code>{token.cidr}</code>}
          <p className="text-xs text-muted-foreground">{token.scopes.map(id=>t(label(id))).join(' · ')}</p>
          {token.expiresAt && <p className="text-xs">{t(Date.parse(token.expiresAt)<=Date.now()?'integrations.expiredToken':'integrations.expires')} · {date(token.expiresAt)}</p>}
          {token.lastUsedAt && <p className="text-xs">{t('integrations.lastUse')} · {date(token.lastUsedAt)}</p>}
        </div>
        <Button size="sm" variant="secondary" onClick={()=>setTask({kind:'tokens',remove:token})}>{t('integrations.revoke')}</Button>
      </div>)}
      {!!usage.length && <details className="mt-3 text-sm"><summary className="cursor-pointer text-primary">{t('integrations.history')}</summary>
        <ol className="mt-2 max-h-80 divide-y overflow-auto">{usage.map((row,i)=><li className="break-all py-2 text-xs" key={i}>
          <div>{date(row.at)} · {tokens.find(v=>v.id===row.tokenId)?.name ?? t('integrations.revoked')} · {row.ip}</div>
          <code>{row.method} {row.path} · {row.status}</code>
        </li>)}</ol>
      </details>}
    </Section>
    <Section icon={<HookIcon size={20}/>} title={t('integrations.webhooks')} hint={t('integrations.hookHint')}>
      <Button className="mb-3" size="sm" onClick={()=>setTask({kind:'webhooks'})}>{t('integrations.newHook')}</Button>
      {!webhooks.length && q.data && <p className="text-sm text-muted-foreground">{t('integrations.emptyHooks')}</p>}
      {webhooks.map(hook=><div key={hook.id} className="flex items-start gap-2 border-t py-3 text-sm">
        <div className="min-w-0 flex-1 space-y-1 break-words">
          <strong>{hook.name}</strong> · {hook.host}
          <p className="text-xs text-muted-foreground">{hook.events.map(id=>t(label(id))).join(' · ')}</p>
          <p className="text-xs">{t('integrations.queue')} · {hook.pending}</p>
          {hook.lastAttemptAt && <p className="text-xs">{t('integrations.lastAttempt')} · {date(hook.lastAttemptAt)} · {hook.lastStatus || t('integrations.failed')}</p>}
        </div>
        <Button size="sm" variant="secondary" onClick={()=>setTask({kind:'webhooks',remove:hook})}>{t('common.delete')}</Button>
      </div>)}
    </Section>
    <p className="mb-2 text-xs text-muted-foreground">{t('integrations.restoreHint')}</p>
    <a className="text-sm text-primary hover:underline" href="https://github.com/CShark-root/multiprotocol/blob/main/docs/integrations.md" target="_blank" rel="noreferrer">{t('integrations.docs')}</a>
    {task && <IntegrationDialog {...task} onClose={()=>setTask(undefined)} refresh={()=>void q.refetch()}/>}
  </>
}

function IntegrationDialog({kind,remove,onClose,refresh}: Task & {onClose:()=>void;refresh:()=>void}) {
  const { t } = useTranslation()
  const isHook = kind === 'webhooks'
  const [selected,setSelected] = useState<string[]>([])
  const [secret,setSecret] = useState('')
  const [busy,setBusy] = useState(false)
  const [error,setError] = useState('')
  const create = t(isHook?'integrations.newHook':'integrations.newToken')
  const revoke = t(isHook?'common.delete':'integrations.revoke')
  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    if(busy) return
    const form = new FormData(e.currentTarget)
    const value = (key:string)=>String(form.get(key)??'').trim()
    setBusy(true)
    setError('')
    try {
      if(remove) {
        await request('DELETE','integrations/'+kind+'/'+remove.id)
        onClose()
      } else {
        const name = value('name')
        const expires = value('expires')
        const body = isHook ? { name, url:value('url'), events:selected } : {name, cidr:value('cidr'), expiresAt:expires?new Date(expires).toISOString():null, scopes:selected}
        const res = await request<{secret:string}>('POST','integrations/'+kind,body)
        setSecret(res.secret)
      }
      refresh()
    } catch(err) {
      setError(err instanceof ApiError && ['invalid_token','invalid_cidr','invalid_webhook','conflict'].includes(err.code)?t('integrations.'+err.code):t('common.error'))
    } finally {setBusy(false)}
  }
  return <Dialog open busy={busy} onClose={onClose} title={secret?t(isHook?'integrations.hookSecret':'integrations.tokenSecret'):remove?revoke:create}>
    {secret ? <div className="space-y-4">
      <p className="text-sm" role="status">{t('integrations.oneTime')}</p>
      <div className="flex items-center gap-2 rounded-lg bg-muted p-3"><code className="min-w-0 flex-1 select-all break-all text-sm">{secret}</code><CopyButton text={secret}/></div>
      <Button onClick={onClose}>{t('common.close')}</Button>
    </div> : <form onSubmit={submit} className="space-y-4">
      {remove ? <p className="break-words text-sm">{t(isHook?'integrations.removeHook':'integrations.removeToken',{name:remove.name})}</p> : <>
        <Field label={t('integrations.name')}>{id=><Input id={id} name="name" required maxLength={64} autoComplete="off"/>}</Field>
        {isHook ? <Field label={t('integrations.url')} hint={t('integrations.urlHint')}>{id=><Input id={id} name="url" type="url" required autoComplete="off" placeholder="https://example.org/hook"/>}</Field> : <>
          <Field label={t('integrations.expires')} hint={t('integrations.expiresHint')}>{id=><Input id={id} name="expires" type="datetime-local"/>}</Field>
          <Field label={t('integrations.cidr')} hint={t('integrations.ipHint')}>{id=><Input id={id} name="cidr" placeholder="192.0.2.0/24"/>}</Field>
        </>}
        <fieldset><legend className="mb-2 text-sm font-medium">{t(isHook?'integrations.events':'integrations.scopes')}</legend>
          {!isHook && <p className="mb-2 text-xs text-muted-foreground">{t('integrations.scopeHint')}</p>}
          {(isHook?events:scopes).map(id=><label key={id} className="flex items-start gap-2 py-1.5 text-sm">
            <input type="checkbox" className="mt-1 accent-primary" checked={selected.includes(id)} onChange={e=>setSelected(e.target.checked?[...selected,id]:selected.filter(v=>v!==id))}/>
            {t(label(id))}
          </label>)}
        </fieldset>
      </>}
      {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
      <div className="flex flex-wrap justify-end gap-2">
        <Button variant="secondary" disabled={busy} onClick={onClose}>{t('common.cancel')}</Button>
        <Button type="submit" variant={remove?'danger':'primary'} disabled={busy||(!remove&&!selected.length)}>{remove?revoke:create}</Button>
      </div>
    </form>}
  </Dialog>
}
