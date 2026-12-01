import { useEffect, useState } from 'react'

export function ConfirmActionItem({ children, onConfirm, className, disabled = false }: {
  children: React.ReactNode
  onConfirm: () => void | Promise<void>
  className?: string
  disabled?: boolean
}) {
  const [armed, setArmed] = useState(false)
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    if (!armed) return
    const timeout = window.setTimeout(() => setArmed(false), 3000)
    return () => window.clearTimeout(timeout)
  }, [armed])
  return <button type="button" className={className} disabled={disabled || busy}
    aria-live="polite" onBlur={() => setArmed(false)}
    onKeyDown={event => { if (event.key === 'Escape') { setArmed(false); event.stopPropagation() } }}
    onClick={async () => {
      if (!armed) { setArmed(true); return }
      setArmed(false)
      setBusy(true)
      try { await onConfirm() } finally { setBusy(false) }
    }}>
    {busy ? '正在处理…' : armed ? '再次点击确认' : children}
  </button>
}
