import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import clsx from 'clsx'
import { MenuGroup, MenuSurface, useAnchoredMaxHeight, useDismissOnOutsidePointer } from '../dsh/index.ts'
import { describeSelection, THINKING_LABELS, THINKING_ORDER, type ModelState } from './bridge.ts'
import css from './ModelThinking.module.css'

/** Design cap for the panel, before the viewport clamp in useAnchoredMaxHeight. */
const PANEL_MAX_HEIGHT = 420
/** Keep the panel off the very edge of the viewport on narrow screens. */
const VIEWPORT_GUTTER = 12

interface Placement {
  left: number
  bottom: number
  width: number
}

export interface ModelThinkingProps {
  state: ModelState
  onSelect: (model: string, thinking: string) => void
}

/**
 * Composer entry for model and thinking level: one trigger that opens a panel
 * holding both choices. Selection applies immediately, the way the composer's
 * own selects always have, so there is no separate save step to lose.
 * @param props.state - current selection, read from the composer on every render.
 * @param props.onSelect - apply a choice; the composer validates it.
 * @returns the trigger and, while open, a body-portaled panel.
 */
export function ModelThinking({ state, onSelect }: ModelThinkingProps) {
  const [open, setOpen] = useState(false)
  const [placement, setPlacement] = useState<Placement | null>(null)
  const rootRef = useRef<HTMLDivElement>(null)
  const triggerRef = useRef<HTMLButtonElement>(null)
  const surfaceRef = useRef<HTMLDivElement>(null)
  const maxHeight = useAnchoredMaxHeight(surfaceRef, PANEL_MAX_HEIGHT, open, VIEWPORT_GUTTER + 8)

  useDismissOnOutsidePointer(rootRef, open, setOpen, surfaceRef)

  // The panel is portaled to the body, so its coordinates are the trigger's,
  // measured against the visual viewport. It grows upward from the composer.
  useLayoutEffect(() => {
    if (!open) return
    const place = () => {
      const trigger = triggerRef.current
      if (!trigger) return
      const rect = trigger.getBoundingClientRect()
      // Anchor to the composer card, not the trigger: the trigger sits inside it,
      // so anchoring there floated the panel over the very text being typed.
      const card = trigger.closest('form, .composer') || trigger
      const cardTop = card.getBoundingClientRect().top
      const width = Math.min(Math.max(rect.width, 280), window.innerWidth - VIEWPORT_GUTTER * 2)
      const left = Math.min(Math.max(VIEWPORT_GUTTER, rect.left), window.innerWidth - width - VIEWPORT_GUTTER)
      setPlacement({ left, bottom: window.innerHeight - cardTop + 8, width })
    }
    place()
    window.addEventListener('resize', place)
    window.addEventListener('scroll', place, true)
    return () => {
      window.removeEventListener('resize', place)
      window.removeEventListener('scroll', place, true)
    }
  }, [open])

  const close = useCallback(() => {
    setOpen(false)
    triggerRef.current?.focus()
  }, [])

  // Escape returns to the composer, matching the rest of the page's layers.
  useEffect(() => {
    if (!open) return
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.stopPropagation()
        close()
      }
    }
    document.addEventListener('keydown', onKey)
    return () => { document.removeEventListener('keydown', onKey) }
  }, [open, close])

  const selected = state.models.find(item => item.id === state.model)
  const levels = THINKING_ORDER.filter(level => selected?.thinking.includes(level))
  const label = describeSelection(state)

  const choose = (model: string, thinking: string) => {
    onSelect(model, thinking)
    close()
  }

  const panel = open && placement ? (
    <MenuSurface
      ref={surfaceRef}
      role="dialog"
      aria-label="选择模型与思考强度"
      className={css.panel}
      style={{
        left: `${placement.left}px`,
        bottom: `${placement.bottom}px`,
        width: `${placement.width}px`,
        maxHeight: `${maxHeight}px`,
      }}
    >
      <div className={css.scroll}>
        <MenuGroup label="对话模型">
          {state.models.map(item => (
            <button
              key={item.id}
              type="button"
              className={clsx(css.row, item.id === state.model && css.rowActive)}
              aria-pressed={item.id === state.model}
              onClick={() => choose(item.id, state.thinking)}
            >
              <span className={css.rowLabel}>{item.label || item.id}</span>
              {item.id === state.model && <span className={css.rowMark} aria-hidden="true">✓</span>}
            </button>
          ))}
        </MenuGroup>
        <MenuGroup label="思考强度">
          <div className={css.levels}>
            {levels.map(level => (
              <button
                key={level}
                type="button"
                className={clsx(css.level, level === state.thinking && css.levelActive)}
                aria-pressed={level === state.thinking}
                onClick={() => choose(state.model, level)}
              >
                {THINKING_LABELS[level] || level}
              </button>
            ))}
          </div>
          <p className={css.note}>{selected?.label || state.model} 会记住你手选的档位</p>
        </MenuGroup>
      </div>
    </MenuSurface>
  ) : null

  return (
    <div className={css.root} ref={rootRef}>
      <button
        ref={triggerRef}
        type="button"
        className={clsx(css.trigger, open && css.triggerOpen)}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-label={`对话模型 ${label.model}，${label.thinking}`}
        onClick={() => setOpen(value => !value)}
      >
        <span className={css.triggerModel}>{label.model}</span>
        <span className={css.triggerSep} aria-hidden="true" />
        <span className={css.triggerThinking}>{label.thinking}</span>
        <svg className={css.chevron} viewBox="0 0 24 24" aria-hidden="true">
          <path d="m6 9 6 6 6-6" />
        </svg>
      </button>
      {panel ? createPortal(panel, document.body) : null}
    </div>
  )
}
