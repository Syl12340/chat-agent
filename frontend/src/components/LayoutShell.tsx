import { useEffect, useRef, useState } from 'react'
import { WorkspaceJobDetail } from './WorkspaceJobs.tsx'
import { AdaptiveMenu } from './AdaptiveMenu.tsx'
import { MenuIcon } from './MenuIcon.tsx'
import { ConfirmActionItem } from './ConfirmActionItem.tsx'
import clsx from 'clsx'
import type { SessionInfo } from '../types/events.ts'
import css from './LayoutShell.module.css'

export interface ArtifactDrawerState {
  shellJob?: { session: string; id: string; kind?: 'workspace_shell' | 'web_script' | 'local_job' }
  open: boolean
  title: string
  eyebrow?: string
  location?: string
  text?: string
  imageUrl?: string
  downloadUrl?: string
  downloadName?: string
  externalUrl?: string
  loading?: boolean
  error?: string
  canPrev?: boolean
  canNext?: boolean
  onPrev?: () => void
  onNext?: () => void
  onReload?: () => void
}

export interface LayoutShellProps {
  sessions: SessionInfo[]
  currentSessionId: string | null
  sessionFilter: string
  onSessionFilterChange: (value: string) => void
  onSelectSession: (id: string) => void
  onDeleteSession: (session: SessionInfo) => void
  onNewChat: () => void
  onResetChat: () => void
  onOpenSettings: () => void
  onOpenLibrary: () => void
  onCloseLibrary: () => void
  library?: React.ReactNode
  pendingBadgeCount?: number
  sidebarCollapsed: boolean
  onToggleSidebarCollapsed: () => void
  mobileDrawerOpen: boolean
  onSetMobileDrawerOpen: (open: boolean) => void
  chatTitle: string
  connectionLabel: string
  isDemo?: boolean
  isOffline?: boolean
  navigationLocked?: boolean
  sessionBusy?: boolean
  showScrollLatest?: boolean
  onScrollLatest?: () => void
  scrollContainerRef?: React.RefObject<HTMLDivElement>
  onConversationScroll?: () => void
  artifactDrawer: ArtifactDrawerState
  onCloseArtifactDrawer: () => void
  modelSelector?: React.ReactNode
  contextPanel?: React.ReactNode
  onExportChat?: () => void
  onCompactChat?: () => void
  composer: React.ReactNode
  /** Optional pinned right-hand workbench (desktop wide screens only). */
  workbench?: React.ReactNode
  children: React.ReactNode
}

function sessionBucket(value: string): string {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return '更早'
  const today = new Date()
  today.setHours(0, 0, 0, 0)
  const diffDays = Math.floor((today.getTime() - new Date(date.getFullYear(), date.getMonth(), date.getDate()).getTime()) / 86400000)
  if (diffDays <= 0) return '今天'
  if (diffDays === 1) return '昨天'
  if (diffDays <= 7) return '最近 7 天'
  if (diffDays <= 30) return '最近 30 天'
  return '更早'
}

/**
 * Gemini / ChatGPT App inspired layout shell:
 * - Collapsible slim sidebar (--surface-sidebar)
 * - Centered 740px reading canvas (--surface-canvas)
 * - Right-side ArtifactDrawer on desktop / bottom sheet on mobile
 */
export function LayoutShell({
  sessions,
  currentSessionId,
  sessionFilter,
  onSessionFilterChange,
  onSelectSession,
  onDeleteSession,
  onNewChat,
  onResetChat,
  onOpenSettings,
  onOpenLibrary,
  onCloseLibrary,
  library,
  pendingBadgeCount = 0,
  sidebarCollapsed,
  onToggleSidebarCollapsed,
  mobileDrawerOpen,
  onSetMobileDrawerOpen,
  chatTitle,
  connectionLabel,
  isDemo = false,
  isOffline = false,
  navigationLocked = false,
  sessionBusy = false,
  showScrollLatest = false,
  onScrollLatest,
  scrollContainerRef,
  onConversationScroll,
  artifactDrawer,
  onCloseArtifactDrawer,
  composer,
  modelSelector, contextPanel, onExportChat, onCompactChat,
  workbench,
  children,
}: LayoutShellProps) {
  const [contextOpen, setContextOpen] = useState(false)
  const [drawerPinned, setDrawerPinned] = useState(false)
  const [drawerWidth, setDrawerWidth] = useState(460)
  const drawerRef = useRef<HTMLElement>(null)
  const drawerDrag = useRef<{ pointerID: number; startY: number } | null>(null)
  const showDrawer = artifactDrawer.open || drawerPinned || Boolean(library)
  const closeDrawer = () => {
    setContextOpen(false)
    setDrawerPinned(false)
    onCloseLibrary()
    onCloseArtifactDrawer()
  }
  const closeDrawerRef = useRef(closeDrawer)
  const toggleContext = () => {
    if (showDrawer && !library) { closeDrawer(); return }
    if (library) onCloseLibrary()
    setDrawerPinned(true)
    setContextOpen(true)
  }
  closeDrawerRef.current = closeDrawer
  useEffect(() => {
    if (artifactDrawer.open) {
      setContextOpen(false)
      onCloseLibrary()
    }
  }, [artifactDrawer.open, artifactDrawer.title])
  useEffect(() => {
    if (!showDrawer) return
    const previous = document.activeElement as HTMLElement | null
    const key = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || document.querySelector('dialog[open], [aria-modal="true"]')) return
      event.preventDefault()
      event.stopImmediatePropagation()
      closeDrawerRef.current()
    }
    const close = () => closeDrawerRef.current()
    window.addEventListener('chat-close-inspector', close)
    document.addEventListener('keydown', key)
    drawerRef.current?.focus({preventScroll:true})
    return () => { window.removeEventListener('chat-close-inspector', close); document.removeEventListener('keydown', key); previous?.isConnected && previous.focus({preventScroll:true}) }
  }, [showDrawer])
  const railOnly = sidebarCollapsed && !mobileDrawerOpen
  const filterNorm = sessionFilter.trim().toLocaleLowerCase()
  const filteredSessions = sessions.filter(item =>
    !filterNorm ||
    `${item.title || ''} ${item.channel?.platform || ''}`.toLocaleLowerCase().includes(filterNorm),
  )

  let lastBucket = ''

  return (
    <div className={css.shell}>
      {mobileDrawerOpen && (
        <button
          type="button"
          className={css.drawerScrim}
          aria-label="关闭会话列表"
          onClick={() => onSetMobileDrawerOpen(false)}
        />
      )}

      <aside
        className={clsx(
          css.sidebar,
          railOnly && css.sidebarCollapsed,
          mobileDrawerOpen && css.sidebarMobileOpen,
        )}
        aria-label="会话导航"
      >
        <div className={css.brandRow}>
          <a className={css.brandLink} href="/" aria-label="chat-agent 首页">
            <img src="/icon-192.png" alt="" width={28} height={28} />
            {!railOnly && <span>chat-agent</span>}
          </a>
        </div>

        <button
          type="button"
          className={css.newChatBtn}
          disabled={navigationLocked}
          onClick={() => { onSetMobileDrawerOpen(false); onNewChat() }}
          title="开始新会话"
        >
          <span aria-hidden="true">＋</span>
          {!railOnly && <span>开始新会话</span>}
        </button>

        {!railOnly && (
          <>
            <label className="sr-only" htmlFor="spa-session-filter">筛选会话标题</label>
            <input
              id="spa-session-filter"
              className={css.filterInput}
              type="search"
              placeholder="筛选会话…"
              maxLength={120}
              value={sessionFilter}
              onChange={event => onSessionFilterChange(event.target.value)}
            />

            <div className={css.listHeading}>
              <span>最近会话</span>
              <span>{sessions.length}</span>
            </div>

            <nav className={css.sessionList} aria-label="历史会话">
              {!sessions.length ? (
                <p className={css.emptySessions}>还没有会话，聊点什么吧。</p>
              ) : !filteredSessions.length ? (
                <p className={css.emptySessions}>没有匹配的会话。</p>
              ) : (
                filteredSessions.map(item => {
                  const bucket = sessionBucket(item.updated_at)
                  const showBucket = bucket !== lastBucket
                  lastBucket = bucket
                  const active = item.id === currentSessionId
                  return (
                    <div key={item.id}>
                      {showBucket && <div className={css.bucketTitle}>{bucket}</div>}
                      <div className={clsx(css.sessionRow, active && css.sessionRowActive)}>
                        <button
                          type="button"
                          className={css.sessionBtn}
                          disabled={navigationLocked || item.unavailable}
                          title={item.title || '新会话'}
                          onClick={() => {
                            onSelectSession(item.id)
                            onSetMobileDrawerOpen(false)
                          }}
                        >
                          {(active ? sessionBusy : item.active) && <span className={css.working} role="img" aria-label="运行中" />}
                          {item.title || '新会话'}
                        </button>
                        <AdaptiveMenu label={`会话操作：${item.title || '新会话'}`} trigger="⋯" disabled={navigationLocked || (active ? sessionBusy : !!item.active)}>
                          <ConfirmActionItem onConfirm={() => onDeleteSession(item)}><MenuIcon name="trash" />删除会话</ConfirmActionItem>
                        </AdaptiveMenu>
                      </div>
                    </div>
                  )
                })
              )}
            </nav>

            <div className={css.sidebarFooter}>
              <button
                type="button"
                className={css.footerBtn}
                disabled={navigationLocked}
                onClick={() => {
                  onSetMobileDrawerOpen(false)
                  onOpenLibrary()
                }}
              >
                <MenuIcon name="library" /><span>资料与任务</span>
                {pendingBadgeCount > 0 && <span className={css.badgeCount}>{pendingBadgeCount}</span>}
              </button>
              <button
                type="button"
                className={css.footerBtn}
                onClick={() => {
                  onSetMobileDrawerOpen(false)
                  onOpenSettings()
                }}
              >
                <MenuIcon name="settings" /><span>设置</span>
              </button>
            </div>
          </>
        )}
        {railOnly && <button type="button" className={css.footerBtn} title="设置" aria-label="设置" onClick={onOpenSettings}><MenuIcon name="settings" /></button>}
      </aside>

      <main className={css.mainPanel}>
        <header className={css.topbar}>
          <div className={css.topbarLeft}>
            <button
              type="button"
              className={clsx(css.iconBtn, css.mobileMenuBtn)}
              aria-label="打开会话列表"
              aria-expanded={mobileDrawerOpen}
              onClick={() => onSetMobileDrawerOpen(true)}
            >
              <svg viewBox="0 0 24 24" aria-hidden="true">
                <path d="M4 6h16M4 12h16M4 18h16" />
              </svg>
            </button>
            <button
              type="button"
              className={clsx(css.iconBtn, css.railToggleBtn)}
              aria-label={sidebarCollapsed ? '展开侧边栏' : '收起侧边栏'}
              aria-expanded={!sidebarCollapsed}
              onClick={onToggleSidebarCollapsed}
              title={sidebarCollapsed ? '展开侧边栏' : '收起侧边栏'}
            >
              <svg viewBox="0 0 24 24" aria-hidden="true">
                <rect x="3" y="4" width="18" height="16" rx="2" />
                <path d="M9 4v16" />
              </svg>
            </button>
            <div className={css.titleWrap}>
              <div className={css.chatTitle}>{modelSelector || chatTitle}</div>
              {connectionLabel && <span className={css.connStatus}>{connectionLabel}</span>}
            </div>
          </div>

          <div className={css.topbarRight}>
            {isDemo && <span className={css.demoPill}>本地演示</span>}
            <button type="button" className={clsx(css.iconBtn, css.desktopContext)} aria-label="上下文与产物" aria-expanded={showDrawer}
              onClick={toggleContext}><svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="4" width="18" height="16" rx="3" /><path d="M15 4v16" /></svg></button>
            <AdaptiveMenu label="会话更多" trigger={<svg width="22" height="22" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="1.7" /><circle cx="12" cy="12" r="1.7" /><circle cx="19" cy="12" r="1.7" /></svg>}>
              <button type="button" data-close-menu="true" disabled={navigationLocked} onClick={onNewChat}><MenuIcon name="compose" />新建对话</button>
              <button type="button" className={css.mobileAction} data-close-menu="true" onClick={toggleContext}><MenuIcon name="panel" />上下文与产物</button>
              <button type="button" data-close-menu="true" onClick={onOpenLibrary}><MenuIcon name="library" />资料与任务</button>
              <hr />
              <button type="button" data-close-menu="true" onClick={onExportChat} disabled={!currentSessionId}><MenuIcon name="export" />导出 Markdown</button>
              <button type="button" data-close-menu="true" onClick={onCompactChat} disabled={navigationLocked || sessionBusy || !currentSessionId}><MenuIcon name="compress" />整理上下文</button>
              <button type="button" data-close-menu="true" onClick={onOpenSettings}><MenuIcon name="settings" />设置</button>
              <hr />
              <ConfirmActionItem disabled={navigationLocked || sessionBusy || !currentSessionId} onConfirm={onResetChat}><MenuIcon name="reset" />重置对话上下文</ConfirmActionItem>
            </AdaptiveMenu>
          </div>
        </header>

        {isOffline && (
          <div className={css.banner} role="status">
            当前离线，恢复连接后将自动同步状态。
          </div>
        )}

        <div
          ref={scrollContainerRef}
          className={css.scrollArea}
          role="region"
          aria-label="聊天内容"
          onScroll={onConversationScroll}
        >
          <div className={css.canvas}>{children}</div>
        </div>

        <div className={css.composerRegion}>
          {showScrollLatest && onScrollLatest && (
            <button type="button" className={css.scrollLatest} onClick={onScrollLatest}>
              ↓ 回到最新消息
            </button>
          )}
          {composer}
        </div>
      </main>

      {workbench}

      {showDrawer && (
        <>
        <button type="button" className={css.inspectorScrim} tabIndex={-1} aria-label="关闭详情抽屉" onClick={closeDrawer} />
        <aside data-inspector="true" ref={drawerRef} tabIndex={-1} style={{width: drawerWidth}} className={css.artifactDrawer} aria-label={library ? '资料与任务' : artifactDrawer.title || '预览抽屉'}>
          <button type="button" className={css.sheetHandle} aria-label="下拉或点击关闭详情"
            onClick={event => { if (event.detail === 0) closeDrawer() }}
            onPointerDown={event => {
              if (!event.isPrimary || event.button !== 0) return
              drawerDrag.current = { pointerID: event.pointerId, startY: event.clientY }
              event.currentTarget.setPointerCapture(event.pointerId)
            }}
            onPointerMove={event => {
              const drag = drawerDrag.current
              if (drag?.pointerID !== event.pointerId) return
              drawerRef.current?.style.setProperty('--drawer-offset', `${Math.max(0, event.clientY - drag.startY)}px`)
            }}
            onPointerUp={event => {
              const drag = drawerDrag.current
              drawerDrag.current = null
              drawerRef.current?.style.removeProperty('--drawer-offset')
              if (drag?.pointerID !== event.pointerId) return
              const distance = event.clientY - drag.startY
              if (Math.abs(distance) < 6 || distance >= 72) closeDrawer()
            }}
            onLostPointerCapture={() => {
              drawerDrag.current = null
              drawerRef.current?.style.removeProperty('--drawer-offset')
            }}><span /></button>
          <div className={css.resizeHandle} role="separator" aria-label="调整详情宽度" aria-orientation="vertical" tabIndex={0}
            aria-valuemin={360} aria-valuemax={640} aria-valuenow={drawerWidth}
            onKeyDown={event => { if (event.key === 'ArrowLeft' || event.key === 'ArrowRight') { event.preventDefault(); setDrawerWidth(w => Math.max(360, Math.min(640, w + (event.key === 'ArrowLeft' ? 20 : -20)))) } }}
            onPointerDown={event => { event.currentTarget.setPointerCapture(event.pointerId) }}
            onPointerMove={event => { if (event.currentTarget.hasPointerCapture(event.pointerId)) setDrawerWidth(Math.max(360, Math.min(640, innerWidth - event.clientX))) }} />
          {!library && <nav className={css.drawerTabs} aria-label="详情分类">
            <button type="button" aria-pressed={!contextOpen} onClick={() => setContextOpen(false)}>产物与终端</button>
            <button type="button" aria-pressed={contextOpen} onClick={() => setContextOpen(true)}>上下文与权限</button>
          </nav>}
          <header className={css.drawerHeader}>
            <div className={css.drawerTitleWrap}>
              {artifactDrawer.eyebrow && !library && !contextOpen && <span className={css.drawerEyebrow}>{artifactDrawer.eyebrow}</span>}
              <h2 className={css.drawerTitle}>{library ? '资料与任务' : contextOpen ? '上下文与权限' : artifactDrawer.title || '产物与终端'}</h2>
            </div>
            <button
              type="button"
              className={css.iconBtn}
              aria-label="关闭预览抽屉"
              onClick={closeDrawer}
            >
              ×
            </button>
          </header>

          <div className={css.drawerBody}>
            {library || (contextOpen ? contextPanel : artifactDrawer.loading ? (
              <p className={css.drawerMeta}>正在读取…</p>
            ) : artifactDrawer.error ? (
              <p className={css.drawerMeta}>{artifactDrawer.error}</p>
            ) : (
              <>
                {artifactDrawer.shellJob && artifactDrawer.shellJob.session === currentSessionId && (
                  <WorkspaceJobDetail key={`${currentSessionId}/${artifactDrawer.shellJob.kind || 'workspace_shell'}/${artifactDrawer.shellJob.id}`}
                    session={currentSessionId} id={artifactDrawer.shellJob.id} kind={artifactDrawer.shellJob.kind || 'workspace_shell'} />
                )}
                {artifactDrawer.location && (
                  <p className={css.drawerMeta}>{artifactDrawer.location}</p>
                )}
                {artifactDrawer.imageUrl && (
                  <img
                    className={css.drawerImage}
                    src={artifactDrawer.imageUrl}
                    alt={artifactDrawer.title}
                  />
                )}
                {artifactDrawer.text !== undefined && !artifactDrawer.imageUrl && (
                  <pre className={css.drawerPre}>{artifactDrawer.text}</pre>
                )}
              </>
            ))}
          </div>

          <footer hidden={contextOpen || Boolean(library) || Boolean(artifactDrawer.shellJob)} className={css.drawerFooter}>
            {artifactDrawer.text !== undefined && !artifactDrawer.imageUrl && (
              <button
                type="button"
                className={css.drawerActionBtn}
                onClick={() => {
                  if (artifactDrawer.text) {
                    void navigator.clipboard?.writeText(artifactDrawer.text).catch(() => {})
                  }
                }}
              >
                复制内容
              </button>
            )}
            {artifactDrawer.onReload && (
              <button type="button" className={css.drawerActionBtn} onClick={artifactDrawer.onReload}>
                刷新
              </button>
            )}
            {artifactDrawer.onPrev && (
              <button
                type="button"
                className={css.drawerActionBtn}
                disabled={!artifactDrawer.canPrev}
                onClick={artifactDrawer.onPrev}
              >
                上一项
              </button>
            )}
            {artifactDrawer.onNext && (
              <button
                type="button"
                className={css.drawerActionBtn}
                disabled={!artifactDrawer.canNext}
                onClick={artifactDrawer.onNext}
              >
                下一项
              </button>
            )}
            {artifactDrawer.externalUrl && (
              <a
                className={css.drawerActionBtn}
                href={artifactDrawer.externalUrl}
                target="_blank"
                rel="noopener noreferrer"
              >
                打开原链接
              </a>
            )}
            {artifactDrawer.downloadUrl && (
              <a
                className={clsx(css.drawerActionBtn, css.drawerPrimaryBtn)}
                href={artifactDrawer.downloadUrl}
                download={artifactDrawer.downloadName || artifactDrawer.title}
              >
                下载文件
              </a>
            )}
          </footer>
        </aside>
        </>
      )}
    </div>
  )
}
