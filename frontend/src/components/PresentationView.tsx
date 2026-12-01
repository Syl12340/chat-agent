import { useState } from 'react'
import clsx from 'clsx'
import type {
  PersistentSurfaceItem,
  PresentationEffect,
  PresentationNode,
  PresentationView as PresentationViewModel,
} from '../types/events.ts'
import css from './PresentationView.module.css'

const SURFACE_LABELS: Record<string, string> = {
  panel: '面板',
  strip: '提示',
  tool_card: '卡片',
}

function toneClass(tone?: string): string | undefined {
  if (tone === 'muted') return css.toneMuted
  if (tone === 'info') return css.toneInfo
  if (tone === 'success') return css.toneSuccess
  if (tone === 'warning') return css.toneWarning
  if (tone === 'danger') return css.toneDanger
  return undefined
}

function renderNode(
  node: PresentationNode | undefined,
  keyPrefix: string,
  onEffect: (effect: PresentationEffect) => void,
): React.ReactNode {
  if (!node) return null

  switch (node.type) {
    case 'stack':
      return (
        <div key={keyPrefix} className={css.stack}>
          {(node.children || []).map((child, idx) => renderNode(child, `${keyPrefix}:${idx}`, onEffect))}
        </div>
      )
    case 'row':
      return (
        <div key={keyPrefix} className={css.row}>
          {(node.children || []).map((child, idx) => renderNode(child, `${keyPrefix}:${idx}`, onEffect))}
        </div>
      )
    case 'text':
      return (
        <p key={keyPrefix} className={clsx(css.text, toneClass(node.tone))}>
          {node.text || ''}
        </p>
      )
    case 'callout':
      return (
        <div key={keyPrefix} className={clsx(css.callout, toneClass(node.tone))}>
          {node.text || ''}
        </div>
      )
    case 'empty_state':
      return (
        <div key={keyPrefix} className={css.emptyState}>
          {node.text || '暂无内容'}
        </div>
      )
    case 'metric':
      return (
        <div key={keyPrefix} className={css.metric}>
          <span className={css.metricLabel}>{node.label || ''}</span>
          <span className={clsx(css.metricValue, toneClass(node.tone))}>
            {node.value || ''}
            {node.unit && <span className={css.metricUnit}>{node.unit}</span>}
          </span>
        </div>
      )
    case 'progress': {
      const pct = Math.max(0, Math.min(100, Math.round((node.progress ?? 0) * 100)))
      return (
        <div key={keyPrefix} className={css.progressWrap}>
          <div className={css.progressHead}>
            <span>{node.label || '进度'}</span>
            <span>{pct}%</span>
          </div>
          <div className={css.progressTrack} role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100}>
            <div className={css.progressFill} style={{ width: `${pct}%` }} />
          </div>
        </div>
      )
    }
    case 'table':
      return (
        <div key={keyPrefix} className={css.tableWrap}>
          <table className={css.table}>
            {node.headers && node.headers.length > 0 && (
              <thead>
                <tr>
                  {node.headers.map((h, i) => (
                    <th key={i}>{h}</th>
                  ))}
                </tr>
              </thead>
            )}
            <tbody>
              {(node.rows || []).map((row, rIdx) => (
                <tr key={rIdx}>
                  {row.map((cell, cIdx) => (
                    <td key={cIdx}>{cell}</td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )
    case 'actions':
      return (
        <div key={keyPrefix} className={css.actions}>
          {(node.actions || []).map(action => (
            <button
              key={action.id}
              type="button"
              className={css.actionBtn}
              onClick={() => onEffect(action.effect)}
            >
              {action.label}
            </button>
          ))}
        </div>
      )
    default:
      return node.text ? (
        <p key={keyPrefix} className={css.text}>
          {node.text}
        </p>
      ) : null
  }
}

export function PresentationView({
  view,
  onEffect,
}: {
  view: PresentationViewModel
  onEffect: (effect: PresentationEffect) => void
}) {
  if (!view.root) {
    return view.fallback ? <p className={css.text}>{view.fallback}</p> : null
  }
  return <>{renderNode(view.root, view.id || 'root', onEffect)}</>
}

export function PersistentSurfaceCard({
  item,
  onDelete,
  onEffect,
}: {
  item: PersistentSurfaceItem
  onDelete: (id: string, revision: number) => Promise<void> | void
  onEffect: (effect: PresentationEffect) => void
}) {
  const [removing, setRemoving] = useState(false)
  const title = item.view.title || SURFACE_LABELS[item.view.surface || ''] || '固定视图'

  const handleRemove = async () => {
    setRemoving(true)
    try {
      await onDelete(item.id, item.revision)
    } finally {
      setRemoving(false)
    }
  }

  return (
    <article className={css.surfaceCard} data-surface={item.id}>
      <header className={css.surfaceHeader}>
        <div>
          <span className={css.surfaceTitle}>{title}</span>
          <span className={css.surfaceMeta}>{` · v${item.revision}`}</span>
        </div>
        <button
          type="button"
          className={css.removeBtn}
          disabled={removing}
          onClick={() => void handleRemove()}
        >
          {removing ? '移除中…' : '移除'}
        </button>
      </header>
      <PresentationView view={item.view} onEffect={onEffect} />
    </article>
  )
}
