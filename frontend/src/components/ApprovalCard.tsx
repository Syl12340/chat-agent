import { useState } from 'react'
import clsx from 'clsx'
import type { ApprovalRequest, DecisionRecord } from '../types/events.ts'
import { extractApprovalTarget, prettyJSON, toolDisplayName } from './toolMeta.ts'
import css from './ApprovalCard.module.css'

export type ApprovalResolution = 'pending' | 'approved_once' | 'approved_session' | 'denied'

export interface ApprovalCardProps {
  request: ApprovalRequest
  argumentsText?: string
  decision?: DecisionRecord
  resolution?: ApprovalResolution
  submitting?: boolean
  error?: string
  canAllowSession?: boolean
  allowSessionUnavailableReason?: string
  onApproveOnce: (request: ApprovalRequest) => void | Promise<void>
  onAllowSession?: (request: ApprovalRequest) => void | Promise<void>
  onDeny?: (request: ApprovalRequest) => void
}

export function ApprovalReceipt({ tool, resolution, id }: { tool: string; resolution: ApprovalResolution; id?: string | undefined }) {
  const label = resolution === 'denied' ? '已拒绝' : resolution === 'approved_session' ? '本会话已授权' : '本次已授权'
  return <details className={css.receipt}>
    <summary><span>{toolDisplayName(tool)}</span><span>{label}</span></summary>
    {id && <div className={css.receiptID}>审批编号 <code>{id}</code></div>}
  </details>
}

/**
 * In-stream DecisionGate / hostGrants approval card.
 * Displays the friendly tool name, target path/domain/command, risk rationale,
 * and confirms the exact operation once.
 */
export function ApprovalCard({
  request,
  argumentsText,
  decision,
  resolution = 'pending',
  submitting = false,
  error = '',
  onApproveOnce,
  onDeny,
}: ApprovalCardProps) {
  const [showArgs, setShowArgs] = useState(false)
  const displayName = toolDisplayName(request.tool)
  const target = extractApprovalTarget(argumentsText)
  const reason = request.reason || decision?.reason || '该操作涉及外部或敏感变更，需要你确认后再继续执行。'
  if (resolution !== 'pending') return <ApprovalReceipt tool={request.tool} resolution={resolution} id={request.id} />

  return (
    <section
      className={css.card}
      aria-label={`操作审批：${displayName}`}
      role="region"
    >
      <header className={css.header}>
        <span className={css.title}>{displayName}</span>
        <span className={css.badge}>待确认</span>
      </header>

      {target && (
        <div className={css.target}>
          <span className={css.targetLabel}>影响范围 · {target.kind}</span>
          <pre className={css.targetValue}>{target.value}</pre>
        </div>
      )}

      <p className={css.reason}>{reason}</p>
      <p className={css.reason}>有效范围 · 仅此操作</p>

      {argumentsText?.trim() && (
        <>
          <button type="button" className={css.argsToggle} aria-expanded={showArgs} onClick={() => setShowArgs(previous => !previous)}>
            {showArgs ? '收起完整参数' : '查看完整参数'}
          </button>
          {showArgs && <pre className={css.argsPre}>{prettyJSON(argumentsText)}</pre>}
        </>
      )}
      {error && <p className={css.error} role="alert">{error}</p>}
      <div className={css.actions}>
          <button type="button" className={clsx(css.btn, css.btnPrimary)} disabled={submitting} onClick={() => void onApproveOnce(request)}>
            {submitting ? '正在确认…' : '仅本次允许'}
          </button>
          {onDeny && (
            <button type="button" className={clsx(css.btn, css.btnDanger)} disabled={submitting} onClick={() => onDeny(request)}>
              拒绝
            </button>
          )}
      </div>
    </section>
  )
}
