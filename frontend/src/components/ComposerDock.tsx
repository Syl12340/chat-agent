import { AdaptiveMenu } from './AdaptiveMenu.tsx'
import { MenuIcon } from './MenuIcon.tsx'
import { useLayoutEffect, useRef } from 'react'
import clsx from 'clsx'
import { type ModelState } from '../model-thinking/ModelThinking.tsx'
import css from './ComposerDock.module.css'

export interface DraftAttachment {
  id: string
  url: string
  name?: string
}

export interface ComposerDockProps {
  value: string
  onChange: (value: string) => void
  isStreaming: boolean
  isSubmitting?: boolean
  isStopping?: boolean
  disabled?: boolean
  canSend?: boolean
  modelState: ModelState
  onSelectModelThinking: (model: string, thinking: string) => void
  drafts?: DraftAttachment[]
  imageHint?: string
  canPickImages?: boolean
  canPickCamera?: boolean
  canPickCourseware?: boolean
  canVoiceInput?: boolean
  hostWorkspaceEnabled?: boolean | null
  hostWorkspaceLabel?: string
  onToggleHostWorkspace?: () => void
  onPickImages?: (files: FileList) => void
  onPickCamera?: (files: FileList) => void
  onRemoveDraft?: (id: string) => void
  onOpenCourseware?: () => void
  onVoiceInput?: () => void
  onSend: () => void
  onSupplement: (text: string) => void
  onStop: () => void
  /** Optional footer slot for context/usage indicator pill. */
  usageBadge?: React.ReactNode
  /** Optional status capsule rendered just above the composer. */
  statusPill?: React.ReactNode
}

/**
 * Floating bottom capsule composer (border-radius: 24px).
 * - Idle: Enter sends new turn, Shift+Enter inserts newline.
 * - Streaming: keeps input enabled with "补充/纠偏" placeholder, standalone Stop button,
 *   and submits via AddSupplement when Enter/Supplement is pressed.
 */
export function ComposerDock({
  value,
  onChange,
  isStreaming,
  isSubmitting = false,
  isStopping = false,
  disabled = false,
  canSend = true,
  drafts = [],
  imageHint = '',
  canPickImages = true,
  canPickCamera = false,
  canPickCourseware = true,
  canVoiceInput = false,
  hostWorkspaceEnabled = null,
  hostWorkspaceLabel = '服务器运维',
  onToggleHostWorkspace,
  onPickImages,
  onPickCamera,
  onRemoveDraft,
  onOpenCourseware,
  onVoiceInput,
  onSend,
  onSupplement,
  onStop,
  usageBadge,
  statusPill,
}: ComposerDockProps) {
  const textareaRef = useRef<HTMLTextAreaElement>(null)
  const fileInputRef = useRef<HTMLInputElement>(null)
  const cameraInputRef = useRef<HTMLInputElement>(null)

  // Auto-resize textarea cleanly without layout jitter
  useLayoutEffect(() => {
    const el = textareaRef.current
    if (!el) return
    const resize = () => {
      const top = el.scrollTop
      const follow = top + el.clientHeight >= el.scrollHeight - 1 || el.selectionEnd === el.value.length
      el.style.height = 'auto'
      el.style.height = el.scrollHeight + 'px'
      el.scrollTop = follow ? el.scrollHeight : top
    }
    resize()
    const observer = new ResizeObserver(resize)
    observer.observe(el)
    return () => observer.disconnect()
  }, [value])

  const trimmed = value.trim()
  const hasDraftImages = drafts.length > 0
  const canSubmitIdle = !disabled && !isSubmitting && canSend && (Boolean(trimmed) || hasDraftImages)
  const canSubmitSupplement = isStreaming && canSend && !disabled && !isSubmitting && Boolean(trimmed) && !hasDraftImages

  const submitCurrent = () => {
    if (isStreaming) {
      if (canSubmitSupplement) {
        onSupplement(trimmed)
      } else if (canSubmitIdle) {
        onSend()
      }
      return
    }
    if (canSubmitIdle) {
      onSend()
    }
  }

  return (
    <div className={css.dockWrap}>
      {statusPill}
      <form
        className={clsx(css.capsule, isStreaming && css.capsuleStreaming)}
        onSubmit={event => {
          event.preventDefault()
          submitCurrent()
        }}
      >
        {drafts.length > 0 && (
          <div className={css.drafts} aria-label="待发送图片">
            {drafts.map((draft, index) => (
              <div key={draft.id} className={css.draftItem}>
                <img src={draft.url} alt={draft.name || '待发送图片'} />
                {onRemoveDraft && (
                  <button
                    type="button"
                    className={css.draftRemove}
                    aria-label={`移除图片 ${index + 1}，共 ${drafts.length} 张`}
                    disabled={disabled || isSubmitting}
                    onClick={() => onRemoveDraft(draft.id)}
                  >
                    <span aria-hidden="true">×</span>
                  </button>
                )}
              </div>
            ))}
          </div>
        )}

        <input
          ref={fileInputRef}
          type="file"
          accept="image/jpeg,image/png"
          multiple
          hidden
          onChange={event => {
            if (event.target.files?.length && onPickImages) {
              onPickImages(event.target.files)
            }
            event.target.value = ''
          }}
        />
        <input
          ref={cameraInputRef}
          type="file"
          accept="image/jpeg,image/png"
          capture="environment"
          hidden
          onChange={event => {
            if (event.target.files?.length && onPickCamera) {
              onPickCamera(event.target.files)
            }
            event.target.value = ''
          }}
        />

        <label className="sr-only" htmlFor="composer-prompt">
          {isStreaming ? '补充或纠偏当前任务' : '给 chat-agent 发消息'}
        </label>
        <textarea
          ref={textareaRef}
          id="composer-prompt"
          className={css.textarea}
          rows={1}
          maxLength={64000}
          disabled={disabled}
          value={value}
          placeholder={
            isStreaming
              ? '补充当前任务…'
              : '发消息…'
          }
          onChange={event => onChange(event.target.value)}
          onKeyDown={event => {
            if (
              event.key === 'Enter' &&
              !event.shiftKey &&
              !event.nativeEvent.isComposing &&
              !window.matchMedia('(pointer: coarse)').matches
            ) {
              event.preventDefault()
              submitCurrent()
            }
          }}
        />

        {imageHint && (
          <p className={css.imageHint} role="status">{imageHint}</p>
        )}

        <div className={css.toolbar}>
          <div className={css.toolbarLeft}>
            <AdaptiveMenu label="添加附件" trigger={<svg aria-hidden="true" width="23" height="23" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round"><path d="M4 12h16M12 4v16" /></svg>} disabled={disabled || isSubmitting}>
              <div className={css.attachments}>
                <button
                  type="button"
                  data-close-menu="true"
                  className={css.menuItem}
                  disabled={!canPickImages || !onPickImages || drafts.length >= 3}
                  onClick={() => {
                    fileInputRef.current?.click()
                  }}
                >
                  <MenuIcon name="photo" size={24} /><span>上传图片</span>
                </button>
                {canPickCamera && onPickCamera && (
                  <button
                    type="button"
                    data-close-menu="true"
                    className={css.menuItem}
                    disabled={!canPickImages || drafts.length >= 3}
                    onClick={() => {
                        cameraInputRef.current?.click()
                    }}
                  >
                    <MenuIcon name="camera" size={24} /><span>拍照</span>
                  </button>
                )}
                {onOpenCourseware && (
                  <button
                    type="button"
                    data-close-menu="true"
                    className={css.menuItem}
                    disabled={!canPickCourseware}
                    onClick={() => {
                        onOpenCourseware()
                    }}
                  >
                    <MenuIcon name="courseware" size={24} /><span>课件资料</span>
                  </button>
                )}
              </div>
              <small className={css.attachmentHint}>{canPickImages ? `已添加 ${drafts.length} / 3 张图片` : '当前模型不支持图片'}</small>
              {canVoiceInput && onVoiceInput && (
                <button type="button" data-close-menu="true" onClick={() => onVoiceInput()}>
                  <MenuIcon name="mic" /><span>语音输入</span>
                </button>
              )}
              {hostWorkspaceEnabled !== null && onToggleHostWorkspace && (
                <button type="button" data-close-menu="true" aria-pressed={hostWorkspaceEnabled}
                  disabled={disabled} onClick={onToggleHostWorkspace}>
                  <MenuIcon name="sandbox" /><span>{hostWorkspaceLabel}</span>
                  <span className={css.workspaceStatus}>{hostWorkspaceEnabled ? '已开启' : '已关闭'}</span>
                </button>
              )}
            </AdaptiveMenu>
          </div>

          <div className={css.toolbarRight}>


            {canVoiceInput && onVoiceInput && !trimmed && !isStreaming && (
              <button className={css.iconBtn} type="button" aria-label="语音输入" disabled={disabled || isSubmitting} onClick={onVoiceInput}>
                <svg viewBox="0 0 24 24" aria-hidden="true"><rect x="9" y="3" width="6" height="12" rx="3" /><path d="M5 11a7 7 0 0 0 14 0M12 18v3" /></svg>
              </button>
            )}
            {isStreaming && (
              <button
                type="button"
                className={css.stopBtn}
                disabled={isStopping}
                aria-label="停止生成"
                onClick={onStop}
              >
                <svg viewBox="0 0 16 16" aria-hidden="true">
                  <rect x="3" y="3" width="10" height="10" rx="2" />
                </svg>
                <span className="sr-only">{isStopping ? '正在停止' : '停止生成'}</span>
              </button>
            )}

            {isStreaming ? (
              trimmed && !hasDraftImages ? (
                <button
                  type="submit"
                  className={css.supplementBtn}
                  disabled={!canSubmitSupplement}
                  aria-label="发送补充提示"
                >
                  补充
                </button>
              ) : hasDraftImages ? (
                <button
                  type="submit"
                  className={css.sendBtn}
                  disabled={!canSubmitIdle}
                  aria-label="加入下一轮队列"
                  title="带图片消息将在当前回复结束后发送"
                >
                  <svg viewBox="0 0 24 24" aria-hidden="true">
                    <path d="M12 19V5M5 12l7-7 7 7" />
                  </svg>
                </button>
              ) : null
            ) : (
              <button
                type="submit"
                className={css.sendBtn}
                disabled={!canSubmitIdle}
                aria-label={isSubmitting ? '正在发送…' : '发送消息'}
              >
                <svg viewBox="0 0 24 24" aria-hidden="true">
                  <path d="M12 19V5M5 12l7-7 7 7" />
                </svg>
              </button>
            )}
          </div>
        </div>
      </form>

      <div className={css.hintRow}>
        <span>{isStreaming ? 'Enter 补充当前任务 · Shift + Enter 换行' : 'Enter 发送 · Shift + Enter 换行'}</span>
        <span>{usageBadge || 'AI 的回答可能存在偏差，请核实重要信息'}</span>
      </div>
    </div>
  )
}
