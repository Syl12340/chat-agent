import { useEffect, useRef } from 'react'

const activeDialogs: HTMLElement[] = []

export function useModalFocus(open: boolean, onClose: () => void) {
  const ref = useRef<HTMLDivElement>(null)
  const close = useRef(onClose)
  close.current = onClose
  useEffect(() => {
    const root = ref.current
    if (!open || !root) return
    const previous = document.activeElement as HTMLElement | null
    activeDialogs.push(root)
    const targets = () => Array.from(root.querySelectorAll<HTMLElement>(
      'button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), a[href], [tabindex="0"]',
    )).filter(element => element.getClientRects().length > 0)
    ;(targets()[0] || root).focus()
    const keydown = (event: KeyboardEvent) => {
      if (activeDialogs.at(-1) !== root || document.querySelector('dialog[open]')) return
      if (event.key === 'Escape') {
        event.preventDefault()
        event.stopImmediatePropagation()
        close.current()
      }
      if (event.key !== 'Tab') return
      const list = targets()
      const first = list[0] || root
      const last = list.at(-1) || root
      if (event.shiftKey && (document.activeElement === first || !root.contains(document.activeElement))) {
        event.preventDefault(); last.focus()
      } else if (!event.shiftKey && (document.activeElement === last || !root.contains(document.activeElement))) {
        event.preventDefault(); first.focus()
      }
    }
    document.addEventListener('keydown', keydown)
    return () => {
      document.removeEventListener('keydown', keydown)
      const index = activeDialogs.indexOf(root)
      if (index >= 0) activeDialogs.splice(index, 1)
      if (previous?.isConnected) previous.focus({ preventScroll: true })
    }
  }, [open])
  return ref
}
