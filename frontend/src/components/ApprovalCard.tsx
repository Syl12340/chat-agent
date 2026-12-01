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
  const riskLabel = decision?.risk ? `风险等级：${decision.risk}` : ''
  const reason = request.reason || decision?.reason || '该操作涉及外部或敏感变更，需要你确认后再继续执行。'
  const resolved = resolution !== 'pending'

  const statusText = resolution === 'approved_once'
    ? (request.id ? '已仅本次允许' : '已签发单次凭证')
    : resolution === 'approved_session'
      ? '已允许本会话'
      : resolution === 'denied'
        ? '已拒绝'
        : '需要确认'

  return (
    <section
      className={clsx(
        css.card,
        (resolution === 'approved_once' || resolution === 'approved_session') && css.cardApproved,
        resolution === 'denied' && css.cardDenied,
      )}
      aria-label={`操作审批：${displayName}`}
      role="region"
    >
      <header className={css.header}>
        <span
          className={clsx(
            css.badge,
            (resolution === 'approved_once' || resolution === 'approved_session') && css.badgeApproved,
            resolution === 'denied' && css.badgeDenied,
          )}
        >
          {statusText}
        </span>
        <span className={css.title}>{displayName}</span>
        {request.tool && request.tool !== displayName && (
          <code className={css.rawName}>{request.tool}</code>
        )}
      </header>

      {target && (
        <div className={css.target}>
          <span className={css.targetLabel}>{target.kind}</span>
          <pre className={css.targetValue}>{target.value}</pre>
        </div>
      )}

      <p className={css.reason}>
        {riskLabel ? `${riskLabel} · ` : ''}{reason}
      </p>

      {argumentsText?.trim() && (
        <>
          <button type="button" className={css.argsToggle} aria-expanded={showArgs} onClick={() => setShowArgs(previous => !previous)}>
            {showArgs ? '收起完整参数' : '查看完整参数'}
          </button>
          {showArgs && <pre className={css.argsPre}>{prettyJSON(argumentsText)}</pre>}
        </>
      )}
      {error && <p className={css.error} role="alert">{error}</p>}
      {!resolved && (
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
      )}
    </section>
  )
}
