import { useEffect, useId, useRef, useState } from 'react'
import clsx from 'clsx'
import { MenuGroup } from '../dsh/index.ts'
import { describeSelection, THINKING_LABELS, THINKING_ORDER, type ModelState } from './bridge.ts'
import css from './ModelThinking.module.css'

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
 * @returns the trigger and, a native dialog that participates in the system back behavior.
 */
export function ModelThinking({ state, onSelect }: ModelThinkingProps) {
  const [open, setOpen] = useState(false)
  const id = useId()
  const triggerRef = useRef<HTMLButtonElement>(null)
  const panelRef = useRef<HTMLDialogElement>(null)

  function position() {
    const panel = panelRef.current
    const trigger = triggerRef.current
    if (!panel?.open || !trigger) return
    const rect = trigger.getBoundingClientRect()
    const composer = trigger.closest('form')?.getBoundingClientRect() ?? rect
    const viewport = window.visualViewport
    const left = viewport?.offsetLeft ?? 0
    const top = viewport?.offsetTop ?? 0
    const width = Math.min(344, (viewport?.width ?? window.innerWidth) - 24)
    panel.style.setProperty('--panel-left', Math.max(left + 12, Math.min(rect.left, left + (viewport?.width ?? window.innerWidth) - width - 12)) + 'px')
    panel.style.setProperty('--panel-width', width + 'px')
    panel.style.setProperty('--panel-bottom', window.innerHeight - composer.top + 8 + 'px')
    panel.style.setProperty('--panel-space', Math.max(0, composer.top - top - 20) + 'px')
  }

  useEffect(() => {
    const viewport = window.visualViewport
    window.addEventListener('resize', position)
    viewport?.addEventListener('resize', position)
    viewport?.addEventListener('scroll', position)
    return () => {
      window.removeEventListener('resize', position)
      viewport?.removeEventListener('resize', position)
      viewport?.removeEventListener('scroll', position)
    }
  }, [])

  function show() {
    const panel = panelRef.current
    if (!panel || panel.open) return
    panel.showModal()
    position()
    panel.querySelector<HTMLElement>('[aria-pressed="true"], .sheet-close')?.focus({preventScroll: true})
    setOpen(true)
  }

  function close() { panelRef.current?.close() }

  const selected = state.models.find(item => item.id === state.model)
  const levels = THINKING_ORDER.filter(level => selected?.thinking.includes(level))
  const label = describeSelection(state)

  const choose = (model: string, thinking: string) => {
    onSelect(model, thinking)
    close()
  }

  const panel = (
    <dialog
      ref={panelRef}
      id={id}
      role="dialog"
      aria-label="选择模型与思考强度"
      className={clsx('chat-sheet', css.panel)}
      onClose={() => {
        setOpen(false)
        triggerRef.current?.focus({preventScroll: true})
      }}
      onClick={event => {
        const rect = event.currentTarget.getBoundingClientRect()
        if (event.target === event.currentTarget &&
            (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom)) close()
      }}
    >
      <header className="sheet-heading">
        <h2>模型与思考强度</h2>
        <button className="icon-button sheet-close" type="button" aria-label="关闭模型选择" onClick={close}>×</button>
      </header>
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
    </dialog>
  )

  return (
    <div className={css.root}>
      <button
        ref={triggerRef}
        type="button"
        className={clsx(css.trigger, open && css.triggerOpen)}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-label={`对话模型 ${label.model}，${label.thinking}`}
        aria-controls={id}
        disabled={!selected}
        onClick={show}
      >
        <span className={css.triggerModel}>{label.model}</span>
        <span className={css.triggerSep} aria-hidden="true" />
        <span className={css.triggerThinking}>{label.thinking}</span>
        <svg className={css.chevron} viewBox="0 0 24 24" aria-hidden="true">
          <path d="m6 9 6 6 6-6" />
        </svg>
      </button>
      {panel}
    </div>
  )
}
