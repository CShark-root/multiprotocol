import logo from '@/logo.svg'
import { useState } from 'react'
import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { ArrowLeft, ArrowRight } from 'lucide-react'
import { Button, Card, Field, Input, PageHeader, Tabs } from '@/components/ui'
import { AddressCard, DomainCard, CoresAutoCard, TotpCard } from './SettingsPage'

const steps = ['address', 'basics', 'security'] as const

export function WelcomePage() {
  const { t } = useTranslation()
  const [index, setIndex] = useState(0)
  const [visited, setVisited] = useState([0])
  const [mode, setMode] = useState<'ip' | 'duck' | 'own'>('ip')
  const [hosts, setHosts] = useState<Partial<Record<typeof mode, string>>>({})
  const setHost = (value: string) => setHosts(old => ({ ...old, [mode]: value }))
  function go(next: number) {
    setIndex(next)
    setVisited(old => old.includes(next) ? old : [...old, next])
    window.scrollTo(0, 0)
  }
  return <main className="mx-auto min-h-dvh max-w-3xl px-4 py-6 sm:px-8 sm:py-12">
    <div className="mb-6 flex items-center gap-2 text-sm font-semibold tracking-tight">
      <img src={logo} className="h-7 w-9" alt="" />MultiProtocol
    </div>
    <PageHeader title={t('welcome.title')} subtitle={t('welcome.subtitle')} />
    <Tabs tabs={steps} value={steps[index]} onChange={v => go(steps.indexOf(v))}
      label={v => t(`welcome.${v}`)} />
    <div hidden={index !== 0}>
      <Card>
        <h2 className="font-semibold">{t('welcome.question')}</h2>
        <div className="mt-3 divide-y">
          {(['ip', 'duck', 'own'] as const).map(v =>
            <label key={v} className="flex cursor-pointer items-start gap-3 py-3 text-sm">
              <input className="mt-1 accent-primary" type="radio" name="address" checked={mode === v} onChange={() => setMode(v)} />
              <span><b className="font-medium">{t(`welcome.${v}`)}</b>
                <span className="mt-1 block text-muted-foreground">{t(`welcome.${v}Hint`)}</span>
              </span>
            </label>)}
        </div>
        {mode === 'own' && <Field label={t('settings.publicHost')}>
          {id => <Input id={id} autoComplete="off" placeholder="vpn.example.org" value={hosts.own ?? ''} onChange={e => setHost(e.target.value.trim())} />}
        </Field>}
      </Card>
      {mode === 'duck' && <div className="mt-4"><DomainCard onSaved={domain => setHosts(old => ({ ...old, duck: domain || undefined }))} /></div>}
    </div>
    {visited.includes(1) && <div hidden={index !== 1} className="space-y-4">
      <AddressCard host={hosts[mode]} onHost={setHost} />
      <CoresAutoCard />
    </div>}
    {visited.includes(2) && <div hidden={index !== 2}><TotpCard /></div>}
    <div className="mt-5 flex flex-wrap items-center justify-between gap-3">
      {index > 0 ? <Button variant="ghost" onClick={() => go(index - 1)}><ArrowLeft className="size-4"/>{t('wizard.back')}</Button> : null}
      {index < steps.length - 1 && <Link to="/" className="text-sm text-muted-foreground hover:underline">{t('welcome.exit')}</Link>}
      {index < steps.length - 1
        ? <Button onClick={() => go(index + 1)}>{t('wizard.next')}<ArrowRight className="size-4"/></Button>
        : <Link to="/" replace className="rounded-xl bg-primary px-4 py-2 text-sm font-medium text-primary-foreground">{t('welcome.finish')}</Link>}
    </div>
  </main>
}
