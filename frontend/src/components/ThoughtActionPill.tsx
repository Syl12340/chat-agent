import { useEffect, useRef, useState } from 'react'
import clsx from 'clsx'
import type { ApprovalRequest, PresentationView, ToolEvent } from '../types/events.ts'
import { ApprovalCard, ApprovalReceipt, type ApprovalResolution } from './ApprovalCard.tsx'
import {
  describeToolEvent,
  extractApprovalRequest,
  extractImageJobId,
  extractOperationId,
  formatDurationMs,
  parseCoursewareOutput,
  parseSearchLinks,
  parseWorkspaceFileOutput,
  prettyJSON,
  type CoursewareExcerptData,
  type WorkspaceFileLink,
} from './toolMeta.ts'
import css from './ThoughtActionPill.module.css'

export interface ThoughtStepItem {
  id: string
  kind: 'reasoning' | 'tool' | 'compaction'
  reasoningText?: string
  reasoningStatus?: 'running' | 'completed' | 'interrupted' | string
  tool?: ToolEvent
  pending?: boolean
  compactionActive?: boolean
  compactionChanged?: boolean
}

export interface ApprovalBinding {
  resolution: ApprovalResolution
  submitting?: boolean
  error?: string
  canAllowSession?: boolean
  onApproveOnce: (request: ApprovalRequest) => void | Promise<void>
  onAllowSession?: (request: ApprovalRequest) => void | Promise<void>
  onDeny?: (request: ApprovalRequest) => void
}

function approvalReceipt(tool: ToolEvent) {
  const view = tool.view?.presentation as PresentationView | undefined
  const stored = view?.id === 'approval_receipt' ? view.root : undefined
  const id = stored?.id || tool.decision?.approval_id
  if (!id) return null
  const denied = stored?.tone === 'warning' || tool.decision?.outcome === 'user_denied'
  return { id, resolution: denied ? 'denied' as const : 'approved_once' as const }
}

export interface ThoughtActionPillProps {
  steps: ThoughtStepItem[]
  isStreaming?: boolean
  elapsedMs?: number
  defaultExpanded?: boolean
  expanded?: boolean
  onToggleExpanded?: (expanded: boolean) => void
  /** Optional custom presentation mount callback (e.g. legacy chat-ui views). */
  mountPresentation?: (host: HTMLElement, presentation: unknown) => (() => void) | void
  onOpenUrl?: (url: string) => void
  onOpenCoursewareExcerpt?: (excerpt: CoursewareExcerptData) => void
  onOpenWorkspaceFile?: (file: WorkspaceFileLink) => void
  onLookupOperation?: (toolName: string, operationId: string) => void
  onInspectOutput?: (title: string, content: string) => void
  onCancelImageJob?: (tool: ToolEvent) => void
  onCheckImageJob?: (tool: ToolEvent) => void
  getApprovalBinding?: (tool: ToolEvent, request: ApprovalRequest) => ApprovalBinding | undefined
}

function summarizePill(steps: ThoughtStepItem[], isStreaming: boolean, elapsedMs?: number): {
  label: string
  tone: 'idle' | 'running' | 'error'
} {
  const tools = steps.filter(step => step.kind === 'tool' && step.tool)
  const reasonings = steps.filter(step => step.kind === 'reasoning' && step.reasoningText)
  const compactions = steps.filter(step => step.kind === 'compaction')

  const runningTool = [...tools].reverse().find(step => {
    const desc = describeToolEvent(step.tool!, step.pending)
    return desc.status === 'running'
  })
  const runningReasoning = reasonings.find(step => step.reasoningStatus === 'running')
  const activeCompaction = compactions.find(step => step.compactionActive)

  const hasError = tools.some(step => describeToolEvent(step.tool!, step.pending).status === 'unfinished')

  if (activeCompaction) {
    return { label: '正在整理上下文…', tone: 'running' }
  }

  if (isStreaming && runningTool?.tool) {
    const desc = describeToolEvent(runningTool.tool, true)
    const stepNo = tools.length > 0 ? ` · 第 ${tools.length} 步` : ''
    return { label: `正在执行 ${desc.title}${desc.hint}${stepNo}`, tone: 'running' }
  }

  if (isStreaming && runningReasoning) {
    const lines = (runningReasoning.reasoningText || '').split('\n').map(l => l.replaceAll('**', '').trim()).filter(Boolean)
    const snippet = lines.at(-1)
    return {
      label: snippet ? `正在思考 · ${snippet.slice(0, 48)}` : '正在思考…',
      tone: 'running',
    }
  }

  const totalToolMs = tools.reduce((sum, item) => sum + (item.tool?.elapsed_ms || 0), 0)
  const displayMs = typeof elapsedMs === 'number' && elapsedMs >= 100 ? elapsedMs : totalToolMs
  const duration = formatDurationMs(displayMs)

  const parts: string[] = []
  if (reasonings.length > 0) {
    parts.push(duration ? `已思考 ${duration}` : '已思考')
  }
  if (tools.length > 0) {
    parts.push(`调用 ${tools.length} 个工具`)
  }
  if (!parts.length && compactions.length > 0) {
    parts.push(compactions.some(c => c.compactionChanged) ? '已整理较早的对话' : '上下文已检查')
  }
  if (!parts.length) {
    parts.push(isStreaming ? '正在处理…' : '查看过程')
  }

  return {
    label: parts.join(' · '),
    tone: hasError ? 'error' : isStreaming ? 'running' : 'idle',
  }
}

function PresentationSlot({
  presentation,
  mountPresentation,
}: {
  presentation: unknown
  mountPresentation: (host: HTMLElement, presentation: unknown) => (() => void) | void
}) {
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const host = ref.current
    if (!host || !presentation) return
    const dispose = mountPresentation(host, presentation)
    return () => {
      if (typeof dispose === 'function') dispose()
      host.replaceChildren()
    }
  }, [presentation, mountPresentation])
  return <div ref={ref} />
}

function ToolTimelineStep({
  item,
  mountPresentation,
  onOpenUrl,
  onOpenCoursewareExcerpt,
  onOpenWorkspaceFile,
  onLookupOperation,
  onInspectOutput,
  onCancelImageJob,
  onCheckImageJob,
  getApprovalBinding,
}: {
  item: ThoughtStepItem
  mountPresentation?: ((host: HTMLElement, presentation: unknown) => (() => void) | void) | undefined
  onOpenUrl?: ((url: string) => void) | undefined
  onOpenCoursewareExcerpt?: ((excerpt: CoursewareExcerptData) => void) | undefined
  onOpenWorkspaceFile?: ((file: WorkspaceFileLink) => void) | undefined
  onLookupOperation?: ((toolName: string, operationId: string) => void) | undefined
  onInspectOutput?: ((title: string, content: string) => void) | undefined
  onCancelImageJob?: ((tool: ToolEvent) => void) | undefined
  onCheckImageJob?: ((tool: ToolEvent) => void) | undefined
  getApprovalBinding?: ((tool: ToolEvent, request: ApprovalRequest) => ApprovalBinding | undefined) | undefined
}) {
  const tool = item.tool!
  const desc = describeToolEvent(tool, item.pending)
  const [open, setOpen] = useState(desc.status === 'unfinished' || desc.status === 'approval_required')
  const searchLinks = parseSearchLinks(tool)
  const courseware = parseCoursewareOutput(tool)
  const workspaceFile = parseWorkspaceFileOutput(tool)
  const operationId = extractOperationId(tool)
  const approvalRequest = extractApprovalRequest(tool)
  const approvalBinding = approvalRequest && getApprovalBinding ? getApprovalBinding(tool, approvalRequest) : undefined
  const receipt = approvalRequest ? null : approvalReceipt(tool)
  const isLongOutput = desc.detail.length > 600 || desc.detail.split('\n').length > 14

  const imageJobId = extractImageJobId(tool)
  let imageJobStatus: string | null = null
  if (imageJobId) {
    imageJobStatus = tool.job_status || null
    if (!imageJobStatus && tool.output) {
      try {
        const parsed = JSON.parse(tool.output) as { status?: string }
        if (parsed.status) imageJobStatus = parsed.status
      } catch {
        imageJobStatus = null
      }
    }
  }

  return (
    <div className={css.step} data-tool-status={desc.status}>
      <button
        type="button"
        className={css.stepHeader}
        aria-expanded={open}
        onClick={() => setOpen(prev => !prev)}
      >
        <span className={css.stepTitle}>
          {desc.title}{desc.hint ? ` ${desc.hint}` : ''}
        </span>
        {desc.context && <span className={css.stepMeta}>{desc.context}</span>}
        <span
          className={clsx(
            css.stepStatus,
            desc.status === 'running' && css.stepStatusRunning,
            desc.status === 'unfinished' && css.stepStatusError,
            desc.status === 'approval_required' && css.stepStatusWarn,
          )}
        >
          {desc.statusLabel}
        </span>
      </button>

      {open && (
        <div className={css.stepBody}>
          {desc.arguments && (
            <div>
              <div className={css.blockLabel}>参数</div>
              <pre className={css.codePre}>{prettyJSON(desc.arguments)}</pre>
            </div>
          )}

          {Boolean(tool.view?.presentation && mountPresentation) && (
            <PresentationSlot
              presentation={tool.view?.presentation}
              mountPresentation={mountPresentation!}
            />
          )}

          {searchLinks.length > 0 && (
            <ul className={css.linkList}>
              {searchLinks.map(link => (
                <li key={link.url}>
                  <a
                    href={link.url}
                    target="_blank"
                    rel="noopener noreferrer"
                    onClick={event => {
                      if (onOpenUrl && !event.ctrlKey && !event.metaKey && !event.shiftKey && event.button === 0) {
                        event.preventDefault()
                        onOpenUrl(link.url)
                      }
                    }}
                  >
                    {link.title}
                  </a>
                </li>
              ))}
            </ul>
          )}

          {courseware?.kind === 'list' && courseware.documents && (
            <ul className={css.linkList}>
              {courseware.documents.map(doc => (
                <li key={doc.name}>
                  {doc.name} · {Math.max(1, Math.ceil(Number(doc.text_bytes || 0) / 1024))} KB 文本
                </li>
              ))}
            </ul>
          )}

          {courseware?.kind === 'excerpt' && (
            <div>
              <div className={css.blockLabel}>{courseware.document}</div>
              <pre className={css.codePre}>{courseware.excerpt}</pre>
              {onOpenCoursewareExcerpt && (
                <div className={css.actionRow}>
                  <button
                    type="button"
                    className={css.inlineBtn}
                    onClick={() => onOpenCoursewareExcerpt(courseware)}
                  >
                    查看引用原文
                  </button>
                </div>
              )}
            </div>
          )}

          {workspaceFile && (
            <div className={css.actionRow}>
              <span className={css.stepMeta}>
                {workspaceFile.name} · {Math.max(1, Math.ceil(workspaceFile.bytes / 1024))} KB
              </span>
              {onOpenWorkspaceFile && (
                <button
                  type="button"
                  className={css.inlineBtn}
                  onClick={() => onOpenWorkspaceFile(workspaceFile)}
                >
                  打开文件
                </button>
              )}
            </div>
          )}

          {!desc.empty && !searchLinks.length && !courseware && !workspaceFile && (
            <div>
              <div className={css.actionRow}>
                <span className={css.blockLabel}>
                  {desc.status === 'running' ? '实时输出' : '返回结果'}
                </span>
                {onInspectOutput && isLongOutput && (
                  <button
                    type="button"
                    className={css.inlineBtn}
                    onClick={() => onInspectOutput(`${desc.title} · 输出`, desc.detail)}
                  >
                    在抽屉中查看全文
                  </button>
                )}
              </div>
              <pre className={css.codePre}>{desc.detail}</pre>
            </div>
          )}

          {(operationId || imageJobId) && (
            <div className={css.actionRow}>
              {operationId && onLookupOperation && (
                <button
                  type="button"
                  className={css.inlineBtn}
                  onClick={() => onLookupOperation(tool.name, operationId)}
                >
                  查询原作业
                </button>
              )}
              {imageJobId && onCheckImageJob && (
                <button
                  type="button"
                  className={css.inlineBtn}
                  onClick={() => onCheckImageJob(tool)}
                >
                  查看图像作业
                </button>
              )}
              {imageJobId && imageJobStatus && ['running', 'queued', 'pending', 'cancel_requested'].includes(imageJobStatus) && onCancelImageJob && (
                <button
                  type="button"
                  className={css.inlineBtn}
                  onClick={() => onCancelImageJob(tool)}
                >
                  取消图像作业
                </button>
              )}
            </div>
          )}
        </div>
      )}

      {approvalRequest && approvalBinding && (
        <ApprovalCard
          request={approvalRequest}
          {...(tool.arguments ? { argumentsText: tool.arguments } : {})}
          {...(tool.decision ? { decision: tool.decision } : {})}
          resolution={approvalBinding.resolution}
          submitting={Boolean(approvalBinding.submitting)}
          error={approvalBinding.error || ''}
          canAllowSession={Boolean(approvalBinding.canAllowSession)}
          onApproveOnce={approvalBinding.onApproveOnce}
          {...(approvalBinding.onAllowSession ? { onAllowSession: approvalBinding.onAllowSession } : {})}
          {...(approvalBinding.onDeny ? { onDeny: approvalBinding.onDeny } : {})}
        />
      )}
      {receipt && <ApprovalReceipt tool={tool.name} {...receipt} />}
    </div>
  )
}

/**
 * Progressive-disclosure capsule replacing <details class="tool-log"> and <details class="reasoning-log">.
 * - While running: single-line shimmer pulse + live step summary.
 * - When completed: auto-collapses into a concise single-line pill; click to expand vertical timeline.
 */
export function ThoughtActionPill({
  steps,
  isStreaming = false,
  elapsedMs,
  defaultExpanded = false,
  expanded: controlledExpanded,
  onToggleExpanded,
  mountPresentation,
  onOpenUrl,
  onOpenCoursewareExcerpt,
  onOpenWorkspaceFile,
  onLookupOperation,
  onInspectOutput,
  onCancelImageJob,
  onCheckImageJob,
  getApprovalBinding,
}: ThoughtActionPillProps) {
  const [internalExpanded, setInternalExpanded] = useState(defaultExpanded)
  const expanded = controlledExpanded !== undefined ? controlledExpanded : internalExpanded
  const summary = summarizePill(steps, isStreaming, elapsedMs)

  // Check if any step has a pending approval; keep inline ApprovalCard visible even when collapsed.
  const pendingApprovals = steps
    .filter(step => step.kind === 'tool' && step.tool)
    .map(step => {
      const req = extractApprovalRequest(step.tool!)
      if (!req) return null
      const binding = getApprovalBinding?.(step.tool!, req)
      return binding ? { tool: step.tool!, req, binding } : null
    })
    .filter((entry): entry is NonNullable<typeof entry> => entry !== null)
  const settledApprovals = steps.flatMap(step => {
    const tool = step.tool
    if (!tool || extractApprovalRequest(tool)) return []
    const receipt = approvalReceipt(tool)
    return receipt ? [{ tool, receipt }] : []
  })

  const toggle = () => {
    const next = !expanded
    if (controlledExpanded === undefined) setInternalExpanded(next)
    onToggleExpanded?.(next)
  }

  return (
    <div className={css.pill}>
      <button
        type="button"
        className={clsx(
          css.summaryBtn,
          summary.tone === 'running' && css.summaryRunning,
          summary.tone === 'error' && css.summaryError,
        )}
        aria-expanded={expanded}
        onClick={toggle}
      >
        <span
          className={clsx(css.dot, summary.tone === 'running' && css.dotRunning)}
          aria-hidden="true"
        />
        <span className={css.summaryText}>{summary.label}</span>
        <svg
          className={clsx(css.chevron, expanded && css.chevronOpen)}
          viewBox="0 0 24 24"
          aria-hidden="true"
        >
          <path d="m6 9 6 6 6-6" />
        </svg>
      </button>

      {!expanded && pendingApprovals.map(({ tool, req, binding }) => (
        <ApprovalCard
          key={`approval:${tool.id}:${req.digest}`}
          request={req}
          {...(tool.arguments ? { argumentsText: tool.arguments } : {})}
          {...(tool.decision ? { decision: tool.decision } : {})}
          resolution={binding.resolution}
          submitting={Boolean(binding.submitting)}
          error={binding.error || ''}
          canAllowSession={Boolean(binding.canAllowSession)}
          onApproveOnce={binding.onApproveOnce}
          {...(binding.onAllowSession ? { onAllowSession: binding.onAllowSession } : {})}
          {...(binding.onDeny ? { onDeny: binding.onDeny } : {})}
        />
      ))}
      {!expanded && settledApprovals.map(({ tool, receipt }) => (
        <ApprovalReceipt key={tool.id} tool={tool.name} {...receipt} />
      ))}

      {expanded && (
        <div className={css.timeline}>
          {steps.map(step => {
            if (step.kind === 'compaction') {
              return (
                <div key={step.id} className={css.step}>
                  <div className={css.stepHeader}>
                    <span className={css.stepTitle}>整理上下文</span>
                    <span className={css.stepStatus}>
                      {step.compactionActive ? '整理中…' : step.compactionChanged ? '已完成' : '无需整理'}
                    </span>
                  </div>
                </div>
              )
            }
            if (step.kind === 'reasoning') {
              return (
                <div key={step.id} className={css.step}>
                  <div className={css.stepHeader}>
                    <span className={css.stepTitle}>
                      {step.reasoningStatus === 'running' ? '正在思考' : step.reasoningStatus === 'interrupted' ? '思考（已停止）' : '思考过程'}
                    </span>
                  </div>
                  <div className={css.stepBody}>
                    <p className={css.reasoningText}>{step.reasoningText}</p>
                  </div>
                </div>
              )
            }
            if (step.kind === 'tool' && step.tool) {
              return (
                <ToolTimelineStep
                  key={step.id}
                  item={step}
                  mountPresentation={mountPresentation}
                  onOpenUrl={onOpenUrl}
                  onOpenCoursewareExcerpt={onOpenCoursewareExcerpt}
                  onOpenWorkspaceFile={onOpenWorkspaceFile}
                  onLookupOperation={onLookupOperation}
                  onInspectOutput={onInspectOutput}
                  onCancelImageJob={onCancelImageJob}
                  onCheckImageJob={onCheckImageJob}
                  getApprovalBinding={getApprovalBinding}
                />
              )
            }
            return null
          })}
        </div>
      )}
    </div>
  )
}
