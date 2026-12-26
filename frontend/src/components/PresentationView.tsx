import { useRef, useState } from 'react'
import clsx from 'clsx'
import type {
  PersistentSurfaceItem,
  PresentationEffect,
  PresentationNode,
  PresentationView as PresentationViewModel,
} from '../types/events.ts'
import css from './PresentationView.module.css'
import { EmbeddedInteractive } from './MarkdownView.tsx'
import { chatStore } from '../store/chatStore.ts'
import { pinWorkbench, wideWorkbench } from '../store/workbench.ts'
import { calculate, calculatorActionPayload, snapToStep } from './calculator.ts'
import { createActionGate } from './surfaceAction.ts'

type Grade = { componentID: string; submit: (choice: string) => Promise<string> }
type DiffAction = (label: string, diff: string, artifactRef?: string) => void
export interface SurfaceActionInput {
  action: string
  payload: Record<string, unknown>
  triggerTurn: boolean
}
export type SurfaceActionHandler = (input: SurfaceActionInput) => Promise<boolean>

// A one-shot action button: it is disabled while its request is in flight and
// a ref closes the window between the click and React's disabled render, so a
// double click can never submit the same action twice.
function ActionButton({ label, pendingLabel, disabled, run }: {
  label: string
  pendingLabel?: string
  disabled?: boolean
  run: () => Promise<boolean>
}) {
  const [busy, setBusy] = useState(false)
  const [done, setDone] = useState(false)
  const gate = useRef<(() => Promise<boolean>) | null>(null)
  return (
    <button
      type="button"
      className={css.actionBtn}
      disabled={busy || Boolean(disabled)}
      onClick={() => {
        if (disabled) return
        if (!gate.current) {
          gate.current = createActionGate(async () => {
            setBusy(true)
            setDone(false)
            try {
              setDone(Boolean(await run()))
            } finally {
              setBusy(false)
              gate.current = null
            }
          })
        }
        void gate.current()
      }}
    >
      {busy ? (pendingLabel || '提交中…') : done ? '已提交' : label}
    </button>
  )
}

function Calculator({ node, onAction }: { node: PresentationNode; onAction?: SurfaceActionHandler | undefined }) {
  const sliders = node.sliders || []
  const [values, setValues] = useState(() => sliders.map(item => snapToStep(item, item.default)))
  const result = calculate(node.formula, values)
  const first = sliders[0]
  const series = first ? Array.from({ length: 17 }, (_, index) =>
    calculate(node.formula, [first.min + (first.max - first.min) * index / 16, ...values.slice(1)])) : []
  const min = Math.min(...series)
  const max = Math.max(...series)
  const points = series.map((value, index) => `${index * 15},${52 - (value - min) / (max - min || 1) * 46}`).join(' ')
  return <div className={css.calculator}>
    {node.label && <strong>{node.label}</strong>}
    {sliders.map((slider, index) => <label key={index} className={css.slider}>
      <span>{slider.label}</span><span>{values[index]} {slider.unit}</span>
      <input type="range" min={slider.min} max={slider.max} step={slider.step} value={values[index]}
        onChange={event => {
          const value = event.currentTarget.valueAsNumber
          setValues(current => current.map((item, i) => i === index ? snapToStep(slider, value) : item))
        }} />
    </label>)}
    <output className={css.metricValue} aria-label="试算结果">{result.toLocaleString('zh-CN', { maximumFractionDigits: 2 })} {node.unit}</output>
    {points && <svg role="img" aria-label={`${first?.label}变化时的结果趋势`} viewBox="0 0 240 58">
      <polyline fill="none" stroke="currentColor" strokeWidth="2" points={points} />
    </svg>}
    {onAction && <div className={css.actions}>
      <ActionButton
        label="按当前参数继续推演"
        pendingLabel="正在提交…"
        run={() => onAction({ action: 'apply_params', payload: calculatorActionPayload(node, values), triggerTurn: true })}
      />
    </div>}
  </div>
}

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

// A guided lesson: the learner walks through ordered steps one at a time.
// Navigation is local UI state — the steps stay part of the same view, so no
// protocol round-trip is needed to move between them.
function GuidedStep({
  node, keyPrefix, onEffect, grade, openDiff, openDiffArtifact, canOpenArtifact, onAction,
}: {
  node: PresentationNode
  keyPrefix: string
  onEffect: (effect: PresentationEffect) => void
  grade?: Grade | undefined
  openDiff?: DiffAction | undefined
  openDiffArtifact?: DiffAction | undefined
  canOpenArtifact?: ((ref: string) => boolean) | undefined
  onAction?: SurfaceActionHandler | undefined
}) {
  const steps = node.children || []
  const [index, setIndex] = useState(0)
  if (!steps.length) return null
  const current = Math.min(Math.max(index, 0), steps.length - 1)
  return (
    <div className={css.guidedStep} data-guided-step="">
      <div className={css.guidedHead}>
        {node.label && <strong>{node.label}</strong>}
        <span className={css.guidedCount} aria-live="polite">第 {current + 1} / {steps.length} 步</span>
      </div>
      <div className={css.guidedBody}>
        {renderNode(steps[current], `${keyPrefix}:${current}`, onEffect, grade, openDiff, openDiffArtifact, canOpenArtifact, onAction)}
      </div>
      <div className={css.guidedNav}>
        <button type="button" className={css.actionBtn} disabled={current === 0} onClick={() => setIndex(current - 1)}>上一步</button>
        <button type="button" className={css.actionBtn} disabled={current >= steps.length - 1} onClick={() => setIndex(current + 1)}>下一步</button>
      </div>
    </div>
  )
}

function renderNode(
  node: PresentationNode | undefined,
  keyPrefix: string,
  onEffect: (effect: PresentationEffect) => void,
  grade?: Grade,
  openDiff?: DiffAction,
  openDiffArtifact?: DiffAction,
  canOpenArtifact?: (ref: string) => boolean,
  onAction?: SurfaceActionHandler,
): React.ReactNode {
  if (!node) return null

  switch (node.type) {
    case 'chart':
    case 'diagram':
    case 'quiz':
      return <EmbeddedInteractive key={keyPrefix} component={node.component} onFillDraft={text => onEffect({ type: 'insert_draft', text })} grade={grade} />
    case 'form_compact':
      return <EmbeddedInteractive key={keyPrefix} component={node.component} onFillDraft={text => onEffect({ type: 'insert_draft', text })} grade={grade}
        {...(onAction ? { onSubmit: (payload: Record<string, unknown>) => onAction({ action: 'submit_form', payload, triggerTurn: true }) } : {})} />
    case 'calc_interactive':
      return <Calculator key={keyPrefix} node={node} {...(onAction ? { onAction } : {})} />
    case 'artifact_diff':
      return <div key={keyPrefix} className={css.diff}>
        <details><summary>{node.label}</summary><pre>{node.text}</pre></details>
        <div className={css.actions}>
          {openDiff && <button type="button" className={css.actionBtn}
            onClick={() => openDiff(node.label || '变更预览', node.text || '')}>在抽屉查看差异</button>}
          {openDiffArtifact && canOpenArtifact?.(node.label || '') && <button type="button" className={css.actionBtn}
            onClick={() => openDiffArtifact(node.label || '变更文件', node.text || '')}>打开关联产物</button>}
        </div>
      </div>
    case 'steps':
      return <ol key={keyPrefix} className={css.steps}>{node.children?.map((child, index) =>
        <li key={child.id || index}>{renderNode(child, `${keyPrefix}:${index}`, onEffect, grade, openDiff, openDiffArtifact, canOpenArtifact, onAction)}</li>)}</ol>
    case 'guided_step':
      return <GuidedStep key={keyPrefix} node={node} keyPrefix={keyPrefix} onEffect={onEffect} grade={grade}
        openDiff={openDiff} openDiffArtifact={openDiffArtifact} canOpenArtifact={canOpenArtifact} onAction={onAction} />
    case 'compare_cards':
      return <div key={keyPrefix} className={css.comparison}>{node.children?.map((child, index) => (
        <section key={child.id || index}>
          {renderNode(child, `${keyPrefix}:${index}`, onEffect, grade, openDiff, openDiffArtifact, canOpenArtifact, onAction)}
          {onAction && <div className={css.actions}>
            <ActionButton
              label="采用此方案"
              pendingLabel="正在采用…"
              run={() => onAction({ action: 'select_option', payload: { option: child.id || `${keyPrefix}:option:${index}` }, triggerTurn: true })}
            />
          </div>}
        </section>
      ))}</div>
    case 'stack':
      return (
        <div key={keyPrefix} className={css.stack}>
          {(node.children || []).map((child, idx) => renderNode(child, `${keyPrefix}:${idx}`, onEffect, grade, openDiff, openDiffArtifact, canOpenArtifact, onAction))}
        </div>
      )
    case 'row':
      return (
        <div key={keyPrefix} className={css.row}>
          {(node.children || []).map((child, idx) => renderNode(child, `${keyPrefix}:${idx}`, onEffect, grade, openDiff, openDiffArtifact, canOpenArtifact, onAction))}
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
    case 'choice_cards':
    case 'follow_up_strip':
      return (
        <div key={keyPrefix} className={clsx(css.actions, node.type === 'choice_cards' && css.choices)}>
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
  grade,
  openDiff,
  canOpenArtifact,
  openDiffArtifact,
  onAction,
}: {
  view: PresentationViewModel
  onEffect: (effect: PresentationEffect) => void
  grade?: Grade | undefined
  openDiff?: DiffAction | undefined
  canOpenArtifact?: ((ref: string) => boolean) | undefined
  openDiffArtifact?: DiffAction | undefined
  onAction?: SurfaceActionHandler | undefined
}) {
  if (!view.root || (view.version !== undefined && view.version !== 1 && view.version !== 2)) {
    return view.fallback ? <p className={css.text}>{view.fallback}</p> : null
  }
  return <>{renderNode(view.root, view.id || 'root', onEffect, grade, openDiff,
    canOpenArtifact && openDiffArtifact ? openDiffArtifact : undefined, canOpenArtifact, onAction)}</>
}

export function PersistentSurfaceCard({
  item,
  onDelete,
  onEffect,
  onAction,
}: {
  item: PersistentSurfaceItem
  onDelete: (id: string, revision: number) => Promise<void> | void
  onEffect: (effect: PresentationEffect) => void
  onAction?: SurfaceActionHandler | undefined
}) {
  const [removing, setRemoving] = useState(false)
  const sessionId = chatStore.getSnapshot().currentSessionId
  const grade: Grade | undefined = sessionId && item.view.review ? {
    componentID: item.view.review.component_id,
    submit: async choice => {
      const route = `/api/sessions/${encodeURIComponent(sessionId)}/surfaces/${encodeURIComponent(item.id)}/review`
      const result = await chatStore.client.json<{ correct: boolean; corrected?: boolean; option?: string; revision?: number }>(route, {
        method: 'POST', body: JSON.stringify({ revision: item.revision, option: choice }),
      })
      if (result.option !== undefined && result.option !== choice) throw new Error('判分结果与当前选项不符，请重新选择后提交')
      if (result.revision !== undefined && result.revision !== item.revision) throw new Error('练习版本已经变化，请重新打开这张卡片')
      return result.correct
        ? (result.corrected ? '回答正确，已订正此前的错题；次日仍会按原记录巩固。' : '回答正确')
        : '这题答错了，已加入次日复习。'
    },
  } : undefined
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
        {item.view.surface === 'panel' && wideWorkbench() && (
          <button type="button" className={css.removeBtn}
            onClick={() => pinWorkbench({ kind: 'surface', key: `surface:${item.id}`, title, view: item.view })}>固定到右侧</button>
        )}
        <button
          type="button"
          className={css.removeBtn}
          disabled={removing}
          onClick={() => void handleRemove()}
        >
          {removing ? '移除中…' : '移除'}
        </button>
      </header>
      <PresentationView view={item.view} onEffect={onEffect} grade={grade}
        {...(onAction ? { onAction } : {})}
        openDiff={(title, text) => chatStore.openTextInDrawer(title, text, '', '变更预览')} />
    </article>
  )
}
