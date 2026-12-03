import { ConfirmActionItem } from './ConfirmActionItem.tsx'
import { useEffect, useState } from 'react'
import clsx from 'clsx'
import type {
  ApprovalRequest,
  ArtifactItem,
  MediaImageRef,
  ToolEvent,
  TurnStats,
} from '../types/events.ts'
import { MarkdownView } from './MarkdownView.tsx'
import { ThoughtActionPill, type ApprovalBinding, type ThoughtStepItem } from './ThoughtActionPill.tsx'
import type { CoursewareExcerptData, WorkspaceFileLink } from './toolMeta.ts'
import css from './MessageTurn.module.css'

export interface MessageTurnModel {
  messageIds?: string[]
  key: string
  role: 'user' | 'assistant'
  text: string
  label?: string
  statusText?: string
  isErrorStatus?: boolean
  isStreaming?: boolean
  isSupplement?: boolean
  isProactive?: boolean
  isInterrupted?: boolean
  steps?: ThoughtStepItem[]
  elapsedMs?: number
  images?: MediaImageRef[]
  artifacts?: ArtifactItem[]
  sourceCount?: number
  modelLabel?: string
  stats?: TurnStats
  canRegenerate?: boolean
  canDeleteTurn?: boolean
  deleteTurnId?: string
  onCare?: () => void
  onSources?: () => void
}

export interface MessageTurnProps {
  turn: MessageTurnModel
  loadImageUrl: (imageId: string) => Promise<string>
  onPreviewImage: (url: string) => void
  onCopy: (text: string) => void
  onRegenerate?: (text: string) => void
  onDeleteTurn?: () => void
  onOpenArtifact: (artifact: ArtifactItem) => void
  onOpenUrl?: (url: string) => void
  onOpenCoursewareExcerpt?: (excerpt: CoursewareExcerptData) => void
  onOpenWorkspaceFile?: (file: WorkspaceFileLink) => void
  onLookupOperation?: (toolName: string, operationId: string) => void
  onInspectOutput?: (title: string, content: string) => void
  onFillDraft?: (text: string) => void
  getApprovalBinding?: (tool: ToolEvent, request: ApprovalRequest) => ApprovalBinding | undefined
}

function compactTokens(value: number): string {
  if (!Number.isFinite(value) || value <= 0) return ''
  if (value >= 1e6) return `${(value / 1e6).toFixed(1).replace(/\.0$/, '')}M`
  if (value >= 1e3) return `${(value / 1e3).toFixed(1).replace(/\.0$/, '')}K`
  return String(value)
}

function formatStatsSummary(stats?: TurnStats): string {
  if (!stats?.steps) return ''
  const usage = stats.usage || {}
  const billed = (usage.input_tokens || 0) + (usage.cache_read_tokens || 0) + (usage.cache_write_tokens || 0)
  const total = usage.total_tokens || billed + (usage.output_tokens || 0)
  const parts: string[] = [`${stats.steps} 步`]
  if (total) parts.push(`${compactTokens(total)} token`)
  if (billed > 0) parts.push(`缓存 ${Math.round(((usage.cache_read_tokens || 0) / billed) * 100)}%`)
  if (stats.decode_ms && usage.output_tokens) {
    const rate = usage.output_tokens / (stats.decode_ms / 1000)
    parts.push(`${rate >= 10 ? Math.round(rate) : rate.toFixed(1)} tok/s`)
  }
  return parts.join(' · ')
}

function formatStatsDetail(stats?: TurnStats): string {
  if (!stats) return ''
  const usage = stats.usage || {}
  const lines: string[] = []
  const billed = (usage.input_tokens || 0) + (usage.cache_read_tokens || 0) + (usage.cache_write_tokens || 0)
  if (billed > 0) {
    lines.push(`未缓存输入：${usage.input_tokens || 0}`)
    lines.push(`缓存读取：${usage.cache_read_tokens || 0}`)
    if (usage.cache_write_tokens) lines.push(`缓存写入：${usage.cache_write_tokens}`)
    lines.push(`缓存命中率：${(((usage.cache_read_tokens || 0) / billed) * 100).toFixed(1)}%`)
  }
  lines.push(`输出 token：${usage.output_tokens || 0}`)
  if (usage.reasoning_tokens) lines.push(`其中思考：${usage.reasoning_tokens}`)
  if (stats.ttft_ms && stats.steps) lines.push(`首字平均：${Math.round(stats.ttft_ms / stats.steps)} ms`)
  if (stats.decode_ms) lines.push(`生成耗时：${(stats.decode_ms / 1000).toFixed(1)} s`)
  return lines.join('\n')
}

function AuthImageTile({
  imageId,
  loadImageUrl,
  onPreview,
}: {
  imageId: string
  loadImageUrl: (id: string) => Promise<string>
  onPreview: (url: string) => void
}) {
  const [url, setUrl] = useState<string>('')
  const [failed, setFailed] = useState(false)

  useEffect(() => {
    let active = true
    loadImageUrl(imageId)
      .then(resolved => {
        if (active) setUrl(resolved)
      })
      .catch(() => {
        if (active) setFailed(true)
      })
    return () => {
      active = false
    }
  }, [imageId, loadImageUrl])

  if (failed) {
    return <div className={css.imagePlaceholder}>图片暂不可用</div>
  }
  if (!url) {
    return <div className={css.imagePlaceholder}>正在加载图片…</div>
  }
  return (
    <button
      type="button"
      className={css.imageBtn}
      aria-label="放大查看图片"
      onClick={() => onPreview(url)}
    >
      <img src={url} alt="对话图片" loading="lazy" />
    </button>
  )
}

function renderUserText(text: string) {
  const marker = '\n\n[QQ 附件接收结果]\n'
  const start = text.lastIndexOf(marker)
  if (start >= 0) {
    try {
      const receipts = JSON.parse(text.slice(start + marker.length)) as Array<{
        name: string
        status: string
        excerpt?: string
      }>
      if (Array.isArray(receipts) && receipts.length > 0) {
        return (
          <>
            <span>{text.slice(0, start)}</span>
            <details className={css.receiptDetails}>
              <summary>QQ 附件 · {receipts.length} 项</summary>
              {receipts.map((r, idx) => (
                <div key={idx}>
                  <p>{r.name} · {r.status}</p>
                  {r.excerpt && <pre>{r.excerpt}</pre>}
                </div>
              ))}
            </details>
          </>
        )
      }
    } catch {
      // Fallback to raw text
    }
  }
  return text
}

/**
 * Bubble-free conversation unit:
 * - User turn: right-aligned soft pill (--surface-user-pill)
 * - Assistant turn: direct prose on --surface-canvas with progressive ThoughtActionPill,
 *   MarkdownView, artifacts, and hover action bar (copy, regenerate, usage, sources).
 */
export function MessageTurn({
  turn,
  loadImageUrl,
  onPreviewImage,
  onCopy,
  onRegenerate,
  onDeleteTurn,
  onOpenArtifact,
  onOpenUrl,
  onOpenCoursewareExcerpt,
  onOpenWorkspaceFile,
  onLookupOperation,
  onInspectOutput,
  onFillDraft,
  getApprovalBinding,
}: MessageTurnProps) {
  const [copied, setCopied] = useState(false)
  const [showUsage, setShowUsage] = useState(false)

  if (turn.role === 'user') {
    return (
      <article className={clsx(css.turn, css.userTurn)} data-message-key={turn.key}>
        {turn.text && <div className={css.userPill}>{renderUserText(turn.text)}</div>}
        {turn.images && turn.images.length > 0 && (
          <div className={css.images}>
            {turn.images.slice(0, 3).map(img => (
              <AuthImageTile
                key={img.id}
                imageId={img.id}
                loadImageUrl={loadImageUrl}
                onPreview={onPreviewImage}
              />
            ))}
          </div>
        )}
        {(turn.isSupplement || turn.statusText || turn.canDeleteTurn) && (
          <div className={css.userMeta}>
            {turn.isSupplement && <span className={css.supplementTag}>已补充提示</span>}
            {turn.statusText && <span>{turn.statusText}</span>}
            {turn.canDeleteTurn && onDeleteTurn && (
              <ConfirmActionItem className={clsx(css.actionBtn)} onConfirm={onDeleteTurn}>删除这轮记录</ConfirmActionItem>
            )}
          </div>
        )}
      </article>
    )
  }

  const usageSummary = formatStatsSummary(turn.stats)
  const hasSteps = Boolean(turn.steps && turn.steps.length > 0)

  return (
    <article className={clsx(css.turn, css.assistantTurn)} data-message-key={turn.key}>
      {(turn.isProactive || turn.isInterrupted) && (
        <div className={css.assistantHeader}>
          <span>
            {turn.label || '助手'}
            {turn.isProactive ? ' · 主动关心' : ''}
            {turn.isInterrupted ? ' · 已停止' : ''}
          </span>
        </div>
      )}

      <div className={css.assistantBody}>
        {hasSteps && (
          <ThoughtActionPill
            steps={turn.steps!}
            isStreaming={Boolean(turn.isStreaming)}
            {...(turn.elapsedMs !== undefined ? { elapsedMs: turn.elapsedMs } : {})}
            {...(onOpenUrl ? { onOpenUrl } : {})}
            {...(onOpenCoursewareExcerpt ? { onOpenCoursewareExcerpt } : {})}
            {...(onOpenWorkspaceFile ? { onOpenWorkspaceFile } : {})}
            {...(onLookupOperation ? { onLookupOperation } : {})}
            {...(onInspectOutput ? { onInspectOutput } : {})}
            {...(getApprovalBinding ? { getApprovalBinding } : {})}
          />
        )}

        {turn.text && (
          <MarkdownView
            content={turn.text}
            onCopy={onCopy}
            {...(onOpenUrl ? { onOpenUrl } : {})}
            {...(onFillDraft ? { onFillDraft } : {})}
          />
        )}

        {turn.images && turn.images.length > 0 && (
          <div className={css.images}>
            {turn.images.map(img => (
              <AuthImageTile
                key={img.id}
                imageId={img.id}
                loadImageUrl={loadImageUrl}
                onPreview={onPreviewImage}
              />
            ))}
          </div>
        )}

        {turn.statusText && (
          <div className={clsx(css.statusLine, turn.isErrorStatus && css.statusError)}>
            {turn.statusText}
          </div>
        )}

        {turn.artifacts && turn.artifacts.length > 0 && (
          <div className={css.artifacts}>
            {turn.artifacts.map(artifact => {
              const name =
                artifact.name ||
                String(artifact.ref || '').split(/[\\/]/).filter(Boolean).pop() ||
                '未命名成果'
              return (
                <button
                  key={`${artifact.download}:${name}`}
                  type="button"
                  className={css.artifactBtn}
                  onClick={() => onOpenArtifact(artifact)}
                >
                  <span>{name}</span>
                  <span className={css.artifactAction}>打开预览</span>
                </button>
              )
            })}
          </div>
        )}
      </div>

      {!turn.isStreaming && (
        <div className={clsx(css.actions, showUsage && css.actionsVisible)}>
          <button
            type="button"
            className={css.actionBtn}
            disabled={!turn.text}
            onClick={() => {
              onCopy(turn.text)
              setCopied(true)
              setTimeout(() => setCopied(false), 1500)
            }}
          >
            {copied ? '已复制' : '复制'}
          </button>

          {turn.canRegenerate && onRegenerate && (
            <button
              type="button"
              className={css.actionBtn}
              onClick={() => onRegenerate(turn.text)}
            >
              重新生成
            </button>
          )}

          {(usageSummary || turn.modelLabel) && (
            <button
              type="button"
              className={css.actionBtn}
              aria-expanded={showUsage}
              onClick={() => setShowUsage(prev => !prev)}
            >
              {usageSummary ? `用量 · ${usageSummary}` : '查看用量'}
            </button>
          )}

          {!!turn.sourceCount && turn.onSources && (
            <button type="button" className={css.actionBtn} onClick={turn.onSources}>
              来源 {turn.sourceCount}
            </button>
          )}

          {turn.onCare && (
            <button type="button" className={css.actionBtn} onClick={turn.onCare}>
              为什么发来
            </button>
          )}
        </div>
      )}

      {showUsage && (turn.modelLabel || turn.stats) && (
        <div className={css.usagePopover}>
          {[turn.modelLabel, formatStatsDetail(turn.stats)].filter(Boolean).join('\n')}
        </div>
      )}
    </article>
  )
}
