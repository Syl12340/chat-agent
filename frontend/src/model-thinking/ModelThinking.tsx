import { useEffect, useId, useRef, useState } from 'react'
import clsx from 'clsx'
import { MenuGroup } from '../dsh/index.ts'
import css from './ModelThinking.module.css'

export interface ModelOption {
  id: string
  label: string
  thinking: string[]
  vision?: boolean
}

export interface ModelState {
  models: ModelOption[]
  model: string
  thinking: string
}

export const THINKING_LABELS: Readonly<Record<string, string>> = Object.freeze({
  off: '关闭',
  medium: '中',
  high: '高',
  ultra: '超高',
})

export const THINKING_ORDER: readonly string[] = Object.freeze(['off', 'medium', 'high', 'ultra'])

export function describeSelection(state: ModelState): { model: string; thinking: string } {
  const model = state.models.find(item => item.id === state.model)
  return {
    model: model?.label || state.model || '模型',
    thinking: state.thinking === 'off' ? '不思考' : `思考 ${THINKING_LABELS[state.thinking] || state.thinking}`,
  }
}

export interface ModelThinkingProps {
  state: ModelState
  disabled?: boolean
  onSelect: (model: string, thinking: string) => void
}

/**
 * Compact model & thinking level switcher embedded inside ComposerDock.
 */
export function ModelThinking({ state, disabled = false, onSelect }: ModelThinkingProps) {
  const [open, setOpen] = useState(false)
  const id = useId()
  const triggerRef = useRef<HTMLButtonElement>(null)
  const panelRef = useRef<HTMLDialogElement>(null)

  function position() {
    const panel = panelRef.current
    const trigger = triggerRef.current
    if (!panel?.open || !trigger) return
    const rect = trigger.getBoundingClientRect()
    const viewport = window.visualViewport
    const left = viewport?.offsetLeft ?? 0
    const top = viewport?.offsetTop ?? 0
    const vw = viewport?.width ?? window.innerWidth
    const vh = viewport?.height ?? window.innerHeight
    const width = Math.min(340, vw - 24)
    const spaceAbove = rect.top - top - 14
    const spaceBelow = top + vh - rect.bottom - 14
    const placeAbove = spaceAbove >= 220 || spaceAbove > spaceBelow
    panel.style.setProperty('--panel-left', `${Math.max(left + 12, Math.min(rect.right - width, left + vw - width - 12))}px`)
    panel.style.setProperty('--panel-width', `${width}px`)
    if (placeAbove) {
      panel.style.removeProperty('--panel-top')
      panel.style.setProperty('--panel-bottom', `${Math.max(12, top + vh - rect.top + 8)}px`)
      panel.style.setProperty('--panel-space', `${Math.max(140, spaceAbove)}px`)
    } else {
      panel.style.removeProperty('--panel-bottom')
      panel.style.setProperty('--panel-top', `${rect.bottom + 8}px`)
      panel.style.setProperty('--panel-space', `${Math.max(140, spaceBelow)}px`)
    }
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
    if (!panel || panel.open || disabled) return
    panel.showModal()
    position()
    panel.querySelector<HTMLElement>('[aria-pressed="true"], .sheet-close')?.focus({ preventScroll: true })
    setOpen(true)
  }

  function close() {
    panelRef.current?.close()
  }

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
      className={css.panel}
      onKeyDown={event => {
        if (!['ArrowDown','ArrowUp'].includes(event.key)) return
        const buttons = Array.from(event.currentTarget.querySelectorAll<HTMLButtonElement>('button:not(:disabled)'))
        const index = buttons.indexOf(document.activeElement as HTMLButtonElement)
        event.preventDefault(); buttons[(index + (event.key === 'ArrowDown' ? 1 : -1) + buttons.length) % buttons.length]?.focus()
      }}
      onClose={() => {
        setOpen(false)
        triggerRef.current?.focus({ preventScroll: true })
      }}
      onClick={event => {
        const rect = event.currentTarget.getBoundingClientRect()
        if (
          event.target === event.currentTarget &&
          (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom)
        ) {
          close()
        }
      }}
    >
      <header className={css.panelHeader}>
        <h2>模型与思考强度</h2>
        <button className={clsx(css.closeBtn, 'sheet-close')} type="button" aria-label="关闭模型选择" onClick={close}>
          ×
        </button>
      </header>
      <div className={css.scroll}>
        <MenuGroup label="对话模型">
          {state.models.map(item => (
            <button
              key={item.id}
              type="button"
              className={clsx(css.row, item.id === state.model && css.rowActive)}
              aria-pressed={item.id === state.model}
              onClick={() => choose(item.id, item.thinking.includes(state.thinking) ? state.thinking : item.thinking[0] || 'off')}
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
        disabled={disabled || !selected}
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
