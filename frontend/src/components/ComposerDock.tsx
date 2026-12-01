import { useEffect, useRef, useState } from 'react'
import clsx from 'clsx'
import { ModelThinking, type ModelState } from '../model-thinking/ModelThinking.tsx'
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
  modelState,
  onSelectModelThinking,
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
}: ComposerDockProps) {
  const textareaRef = useRef<HTMLTextAreaElement>(null)
  const fileInputRef = useRef<HTMLInputElement>(null)
  const cameraInputRef = useRef<HTMLInputElement>(null)
  const menuWrapRef = useRef<HTMLDivElement>(null)
  const [menuOpen, setMenuOpen] = useState(false)

  // Auto-resize textarea cleanly without layout jitter
  useEffect(() => {
    const el = textareaRef.current
    if (!el) return
    el.style.height = 'auto'
    el.style.height = `${Math.min(el.scrollHeight, 180)}px`
  }, [value])

  // Close attachment menu when clicking outside
  useEffect(() => {
    if (!menuOpen) return
    const handleOutside = (event: MouseEvent) => {
      if (menuWrapRef.current && !menuWrapRef.current.contains(event.target as Node)) {
        setMenuOpen(false)
      }
    }
    const handleKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setMenuOpen(false)
    }
    document.addEventListener('mousedown', handleOutside)
    document.addEventListener('keydown', handleKey)
    return () => {
      document.removeEventListener('mousedown', handleOutside)
      document.removeEventListener('keydown', handleKey)
    }
  }, [menuOpen])

  const trimmed = value.trim()
  const hasDraftImages = drafts.length > 0
  const canSubmitIdle = !disabled && !isSubmitting && canSend && (Boolean(trimmed) || hasDraftImages)
  const canSubmitSupplement = isStreaming && !disabled && !isSubmitting && Boolean(trimmed) && !hasDraftImages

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
      <form
        className={clsx(css.capsule, isStreaming && css.capsuleStreaming)}
        onSubmit={event => {
          event.preventDefault()
          submitCurrent()
        }}
      >
        {drafts.length > 0 && (
          <div className={css.drafts} aria-label="待发送图片">
            {drafts.map(draft => (
              <div key={draft.id} className={css.draftItem}>
                <img src={draft.url} alt={draft.name || '待发送图片'} />
                {onRemoveDraft && (
                  <button
                    type="button"
                    className={css.draftRemove}
                    aria-label="移除图片"
                    disabled={disabled || isSubmitting}
                    onClick={() => onRemoveDraft(draft.id)}
                  >
                    ×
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
              ? '补充/纠偏（回车立即发送补充提示，不打断当前推理）…'
              : '给 chat-agent 发消息…'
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
          <div className={css.toolbarLeft} ref={menuWrapRef}>
            <button
              type="button"
              className={css.iconBtn}
              aria-label="添加附件或挂载工作区资料"
              aria-expanded={menuOpen}
              disabled={disabled || isSubmitting}
              onClick={() => setMenuOpen(prev => !prev)}
            >
              <svg viewBox="0 0 24 24" aria-hidden="true">
                <path d="M12 5v14M5 12h14" />
              </svg>
            </button>

            {menuOpen && (
              <div className={css.menu} role="menu" aria-label="附件与工作区挂载">
                <button
                  type="button"
                  role="menuitem"
                  className={css.menuItem}
                  disabled={!canPickImages || !onPickImages || drafts.length >= 3}
                  onClick={() => {
                    setMenuOpen(false)
                    fileInputRef.current?.click()
                  }}
                >
                  <span>上传图片（最多 3 张）</span>
                </button>
                {canPickCamera && onPickCamera && (
                  <button
                    type="button"
                    role="menuitem"
                    className={css.menuItem}
                    disabled={!canPickImages || drafts.length >= 3}
                    onClick={() => {
                      setMenuOpen(false)
                      cameraInputRef.current?.click()
                    }}
                  >
                    <span>拍照上传</span>
                  </button>
                )}
                {onOpenCourseware && (
                  <button
                    type="button"
                    role="menuitem"
                    className={css.menuItem}
                    disabled={!canPickCourseware}
                    onClick={() => {
                      setMenuOpen(false)
                      onOpenCourseware()
                    }}
                  >
                    <span>挂载课件资料</span>
                  </button>
                )}
                {canVoiceInput && onVoiceInput && (
                  <button
                    type="button"
                    role="menuitem"
                    className={css.menuItem}
                    onClick={() => {
                      setMenuOpen(false)
                      onVoiceInput()
                    }}
                  >
                    <span>语音输入</span>
                  </button>
                )}
              </div>
            )}

            {hostWorkspaceEnabled !== null && onToggleHostWorkspace && (
              <button
                type="button"
                className={clsx(css.hostToggle, hostWorkspaceEnabled && css.hostToggleActive)}
                aria-pressed={hostWorkspaceEnabled}
                disabled={disabled}
                onClick={onToggleHostWorkspace}
                title="切换当前会话的主机/运维工具挂载状态"
              >
                {hostWorkspaceEnabled ? `${hostWorkspaceLabel} · 已挂载` : hostWorkspaceLabel}
              </button>
            )}

            {isStreaming && (
              <span className={css.supplementTag} title="输入后回车将通过 AddSupplement 注入运行中的轮次">
                运行中可补充
              </span>
            )}
          </div>

          <div className={css.toolbarRight}>
            <ModelThinking
              state={modelState}
              disabled={disabled || isSubmitting}
              onSelect={onSelectModelThinking}
            />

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
                <span>{isStopping ? '正在停止' : '停止生成'}</span>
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
                  补充提示
                </button>
              ) : (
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
              )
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
