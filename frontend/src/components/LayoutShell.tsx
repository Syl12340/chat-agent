import clsx from 'clsx'
import type { SessionInfo } from '../types/events.ts'
import css from './LayoutShell.module.css'

export interface ArtifactDrawerState {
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
  onOpenAgentPanels: () => void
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
  showScrollLatest?: boolean
  onScrollLatest?: () => void
  scrollContainerRef?: React.RefObject<HTMLDivElement>
  onConversationScroll?: () => void
  artifactDrawer: ArtifactDrawerState
  onCloseArtifactDrawer: () => void
  composer: React.ReactNode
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
  onOpenAgentPanels,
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
  showScrollLatest = false,
  onScrollLatest,
  scrollContainerRef,
  onConversationScroll,
  artifactDrawer,
  onCloseArtifactDrawer,
  composer,
  children,
}: LayoutShellProps) {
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
          sidebarCollapsed && css.sidebarCollapsed,
          mobileDrawerOpen && css.sidebarMobileOpen,
        )}
        aria-label="会话导航"
      >
        <div className={css.brandRow}>
          <a className={css.brandLink} href="/" aria-label="chat-agent 首页">
            <img src="/icon-192.png" alt="" width={28} height={28} />
            {!sidebarCollapsed && <span>chat-agent</span>}
          </a>
        </div>

        <button
          type="button"
          className={css.newChatBtn}
          disabled={navigationLocked}
          onClick={onNewChat}
          title="开始新会话"
        >
          <span aria-hidden="true">＋</span>
          {!sidebarCollapsed && <span>开始新会话</span>}
        </button>

        {!sidebarCollapsed && (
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
                          {item.title || '新会话'}
                        </button>
                        <button
                          type="button"
                          className={css.sessionDelete}
                          disabled={navigationLocked}
                          aria-label={`删除会话 ${item.title || '新会话'}`}
                          title="删除会话"
                          onClick={() => onDeleteSession(item)}
                        >
                          ×
                        </button>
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
                  onOpenAgentPanels()
                }}
              >
                <span>记忆、日程与工作台</span>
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
                <span>设置与连接</span>
              </button>
            </div>
          </>
        )}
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
              <span className={css.chatTitle}>{chatTitle}</span>
              {connectionLabel && <span className={css.connStatus}>{connectionLabel}</span>}
            </div>
          </div>

          <div className={css.topbarRight}>
            {isDemo && <span className={css.demoPill}>本地演示</span>}
            <button
              type="button"
              className={css.iconBtn}
              disabled={navigationLocked || !currentSessionId}
              aria-label="重置当前会话"
              title="重置当前会话"
              onClick={onResetChat}
            >
              <svg viewBox="0 0 24 24" aria-hidden="true">
                <path d="M4 10a8 8 0 1 1 1 7M4 4v6h6" />
              </svg>
            </button>
            <button
              type="button"
              className={css.iconBtn}
              aria-label="设置"
              title="设置"
              onClick={onOpenSettings}
            >
              <svg viewBox="0 0 24 24" aria-hidden="true">
                <circle cx="12" cy="12" r="3" />
                <path d="M12 2v3M12 19v3M4.93 4.93l2.12 2.12M16.95 16.95l2.12 2.12M2 12h3M19 12h3M4.93 19.07l2.12-2.12M16.95 7.05l2.12-2.12" />
              </svg>
            </button>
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

      {artifactDrawer.open && (
        <aside className={css.artifactDrawer} aria-label={artifactDrawer.title || '预览抽屉'}>
          <header className={css.drawerHeader}>
            <div className={css.drawerTitleWrap}>
              <span className={css.drawerEyebrow}>{artifactDrawer.eyebrow || '详情与产物'}</span>
              <h2 className={css.drawerTitle} title={artifactDrawer.title}>{artifactDrawer.title}</h2>
            </div>
            <button
              type="button"
              className={css.iconBtn}
              aria-label="关闭预览抽屉"
              onClick={onCloseArtifactDrawer}
            >
              ×
            </button>
          </header>

          <div className={css.drawerBody}>
            {artifactDrawer.loading ? (
              <p className={css.drawerMeta}>正在读取…</p>
            ) : artifactDrawer.error ? (
              <p className={css.drawerMeta}>{artifactDrawer.error}</p>
            ) : (
              <>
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
            )}
          </div>

          <footer className={css.drawerFooter}>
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
      )}
    </div>
  )
}
