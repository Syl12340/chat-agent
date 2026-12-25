import { useEffect, useRef, useState, type ReactNode } from 'react'
import css from './AdaptiveMenu.module.css'
import { MenuIcon } from './MenuIcon.tsx'

/** One top-layer surface: anchored on desktop, a sheet on narrow screens. */
export function AdaptiveMenu({ label, trigger, children, disabled = false }: {
  label: string; trigger: ReactNode; children: ReactNode; disabled?: boolean
}) {
  const anchor = useRef<HTMLButtonElement>(null)
  const panel = useRef<HTMLDialogElement>(null)
  const [open, setOpen] = useState(false)
  const position = () => {
    const el = panel.current, rect = anchor.current?.getBoundingClientRect()
    if (!el || !rect || !el.open) return
    const width = Math.min(320, innerWidth - 24)
    el.style.setProperty('--left', `${Math.max(12, Math.min(rect.left, innerWidth - width - 12))}px`)
    el.style.setProperty('--top', `${Math.max(12, Math.min(rect.bottom + 8, innerHeight - el.offsetHeight - 12))}px`)
  }
  useEffect(() => {
    window.addEventListener('resize', position)
    return () => window.removeEventListener('resize', position)
  }, [])
  return <>
    <button ref={anchor} type="button" className={css.trigger} aria-label={label}
      aria-haspopup="dialog" aria-expanded={open} disabled={disabled} onClick={() => {
        panel.current?.showModal(); position(); setOpen(true)
      }}>{trigger}</button>
    <dialog ref={panel} className={css.panel} aria-label={label} onClose={() => {
      setOpen(false); anchor.current?.focus({ preventScroll: true })
    }} onCancel={event => { event.stopPropagation() }} onClick={event => {
      if (event.target === event.currentTarget) {
        const r = event.currentTarget.getBoundingClientRect()
        if (event.clientX < r.left || event.clientX > r.right || event.clientY < r.top || event.clientY > r.bottom) panel.current?.close()
      }
    }} onKeyDown={event => {
      if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key) || /INPUT|TEXTAREA|SELECT/.test((event.target as HTMLElement).tagName)) return
      const buttons = Array.from(event.currentTarget.querySelectorAll<HTMLButtonElement>('button:not(:disabled)')).filter(b => b.getClientRects().length)
      const index = buttons.indexOf(document.activeElement as HTMLButtonElement)
      const next = event.key === 'Home' ? 0 : event.key === 'End' ? buttons.length - 1 : (index + (event.key === 'ArrowUp' ? -1 : 1) + buttons.length) % buttons.length
      event.preventDefault(); buttons[next]?.focus()
    }}>
      <header><strong>{label}</strong><button type="button" aria-label={`关闭${label}`} onClick={() => panel.current?.close()}><MenuIcon name="close" size={18} /></button></header>
      <div className={css.items} onClick={event => {
        const button = (event.target as HTMLElement).closest('button')
        if (button?.dataset.closeMenu === 'true') panel.current?.close()
      }}>{children}</div>
    </dialog>
  </>
}
