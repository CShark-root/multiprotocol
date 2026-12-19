import { useEffect, useRef, useState, type MouseEvent } from 'react'
import { useTranslation } from 'react-i18next'
import QRCode from 'qrcode'
import { Check, Copy, Download, QrCode } from 'lucide-react'
import { Button } from './ui'

export function CopyButton({ text }: { text: string }) {
  const { t } = useTranslation()
  const [result, setResult] = useState<'idle' | 'copied' | 'failed'>('idle')
  const timer = useRef<number | undefined>(undefined)
  useEffect(() => () => window.clearTimeout(timer.current), [])
  const copied = result === 'copied'
  async function copy(event: MouseEvent<HTMLButtonElement>) {
    const button = event.currentTarget
    window.clearTimeout(timer.current)
    try {
      await navigator.clipboard.writeText(text)
    } catch {
      // Outside a modal dialog the rest of the document is inert.
      const ta = document.createElement('textarea')
      ta.value = text
      ta.readOnly = true
      ta.className = 'fixed top-0 left-0 opacity-0 pointer-events-none'
      const parent = button.closest('dialog') ?? document.body
      parent.appendChild(ta)
      try {
        ta.select()
        if (!document.execCommand('copy')) {
          setResult('failed')
          return
        }
      } catch {
        setResult('failed')
        return
      } finally {
        ta.remove()
        button.focus({ preventScroll: true })
      }
    }
    setResult('copied')
    timer.current = window.setTimeout(() => setResult('idle'), 1500)
  }
  return (
    <Button type="button" variant="secondary" size="sm" aria-live="polite" onClick={copy}>
      {copied ? <Check className="h-4 w-4 text-success" /> : <Copy className="h-4 w-4" />}
      {copied ? t('connect.copied') : result === 'failed' ? t('connect.copyFailed') : t('connect.copy')}
    </Button>
  )
}

export function QrImage({ text, size = 220 }: { text: string; size?: number }) {
  return <QrContent key={text} text={text} size={size} />
}

function QrContent({ text, size }: { text: string; size: number }) {
  const { t } = useTranslation()
  const [src, setSrc] = useState('')
  const [tooLong, setTooLong] = useState(false)
  useEffect(() => {
    let alive = true
    setTooLong(false)
    // Long keys (Amnezia vpn://) need the lowest error correction to fit, or do not fit at all.
    QRCode.toDataURL(text, { margin: 4, width: size * 2, errorCorrectionLevel: new TextEncoder().encode(text).length > 1500 ? 'L' : 'M' })
      .then((url) => alive && setSrc(url))
      .catch(() => alive && setTooLong(true))
    return () => {
      alive = false
    }
  }, [text, size])
  if (tooLong) return <p className="text-sm text-muted-foreground">{t('connect.qrTooLong')}</p>
  return (
    <div className="inline-block min-w-0 max-w-full rounded-xl bg-white p-2">
      {src ? <img src={src} width={size} height={size} alt="QR" /> : <div style={{ width: size, height: size }} />}
    </div>
  )
}

export function WireGuardRow({ name, id, profile }: { name: string; id: number; profile: string }) {
  const { t } = useTranslation()
  const [qr, setQr] = useState(false)
  function download() {
    const url = URL.createObjectURL(new Blob([profile], { type: 'application/octet-stream' }))
    const a = document.createElement('a')
    a.href = url
    a.download = `wg${id}.conf`
    a.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
  return (
    <div className="space-y-2 rounded-xl border p-3.5 wrap-anywhere">
      <div className="text-sm font-medium">{name === 'WireGuard' ? name : `${name} · WireGuard`}</div>
      <p className="text-xs text-muted-foreground">{t('connect.wireguardHint')}</p>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" onClick={download}><Download className="size-4" />{t('connect.wireguardDownload')}</Button>
        <Button variant="secondary" size="sm" aria-expanded={qr} onClick={() => setQr(!qr)}>
          <QrCode className="size-4" />{qr ? t('connect.hideQr') : t('connect.showQr')}
        </Button>
        <CopyButton text={profile} />
      </div>
      {qr && <div className="flex justify-center"><QrImage text={profile} /></div>}
    </div>
  )
}

/** A link with copy and an optional QR code. */
export function ShareRow({ label, text, hint }: { label: string; text: string; hint?: string }) {
  const { t } = useTranslation()
  const [qr, setQr] = useState(false)
  return (
    <div className="min-w-0 rounded-xl border p-3.5 wrap-anywhere">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="text-sm font-medium">{label}</div>
        <div className="flex flex-wrap gap-2">
          <Button type="button" variant="ghost" size="sm" aria-expanded={qr} onClick={() => setQr(!qr)}>
            <QrCode className="h-4 w-4" />
            {qr ? t('connect.hideQr') : t('connect.showQr')}
          </Button>
          <CopyButton text={text} />
        </div>
      </div>
      {hint && <p className="mt-1 text-xs text-muted-foreground">{hint}</p>}
      <code className="mt-2 block truncate rounded-lg bg-muted px-2.5 py-1.5 text-xs text-muted-foreground" title={text}>
        {text}
      </code>
      {qr && (
        <div className="mt-3 flex justify-center">
          <QrImage text={text} />
        </div>
      )}
    </div>
  )
}
