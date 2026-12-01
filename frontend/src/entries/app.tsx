import { useEffect, useRef, useState } from 'react'
import { createRoot } from 'react-dom/client'
import '../styles/tokens.css'
import '../styles/base.css'
import '../dsh/input-modality.ts'
import { AgentPanelsModal } from '../components/AgentPanelsModal.tsx'
import { AuthOverlay } from '../components/AuthOverlay.tsx'
import { ComposerDock } from '../components/ComposerDock.tsx'
import { LayoutShell } from '../components/LayoutShell.tsx'
import { MessageTurn } from '../components/MessageTurn.tsx'
import { SettingsModal } from '../components/SettingsModal.tsx'
import modalCss from '../components/Modals.module.css'
import { chatStore, useChatStore } from '../store/chatStore.ts'
import appCss from './app.module.css'

const SUGGESTIONS = [
  {
    icon: '◷',
    title: '看看此刻的时间',
    sub: '用时间工具，开启今天的对话',
    prompt: '现在几点？请查一下当前 UTC 时间。',
  },
  {
    icon: '✧',
    title: '一起梳理想法',
    sub: '把脑海里的碎片，一点点拼起来',
    prompt: '我有一个想法还没想清楚。请先问我一个问题，帮我一起梳理。',
  },
  {
    icon: '⌁',
    title: '从一小步开始',
    sub: '让有点遥远的目标，变得具体',
    prompt: '我想把一个目标拆成今天就能开始的小步骤。请先问问我是什么目标。',
  },
] as const

function readRailCollapsed(): boolean {
  try {
    return localStorage.getItem('chat-rail') === '1'
  } catch {
    return false
  }
}

function ChatApp() {
  const snap = useChatStore()
  const [sidebarCollapsed, setSidebarCollapsed] = useState(readRailCollapsed)
  const [mobileDrawerOpen, setMobileDrawerOpen] = useState(false)
  const [settingsOpen, setSettingsOpen] = useState(false)
  const [agentPanelsOpen, setAgentPanelsOpen] = useState(false)
  const [followBottom, setFollowBottom] = useState(true)
  const scrollRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    if (typeof navigator !== 'undefined' && /ChatAgentAndroid\//.test(navigator.userAgent)) {
      document.body.dataset.nativeInsets = ''
    }
    const onOnline = () => chatStore.setOffline(false)
    const onOffline = () => chatStore.setOffline(true)
    const onVisibility = () => {
      if (document.visibilityState === 'visible') void chatStore.refreshHistory()
    }
    const onOpenSession = (event: Event) => {
      const sid = String((event as CustomEvent<{ session_id?: string }>).detail?.session_id || '')
      if (/^[A-Za-z0-9_-]{1,128}$/.test(sid)) {
        void chatStore.selectSession(sid)
      }
    }
    window.addEventListener('online', onOnline)
    window.addEventListener('offline', onOffline)
    document.addEventListener('visibilitychange', onVisibility)
    window.addEventListener('chat-native-open-session', onOpenSession)

    // Register global Android back-gesture dismissal hook
    const win = window as unknown as { chatDismissTopLayer?: () => boolean }
    win.chatDismissTopLayer = () => {
      if (snap.previewImageUrl) {
        chatStore.setPreviewImageUrl('')
        return true
      }
      if (snap.artifactDrawer.open) {
        chatStore.closeArtifactDrawer()
        return true
      }
      if (settingsOpen) {
        setSettingsOpen(false)
        return true
      }
      if (agentPanelsOpen) {
        setAgentPanelsOpen(false)
        return true
      }
      if (mobileDrawerOpen) {
        setMobileDrawerOpen(false)
        return true
      }
      return false
    }

    const params = new URLSearchParams(location.hash.startsWith('#') ? location.hash.slice(1) : '')
    const launchToken = params.get('access_token') || ''
    if (launchToken && /^[A-Za-z0-9_-]{32,256}$/.test(launchToken)) {
      history.replaceState(null, '', location.pathname + location.search)
      void chatStore.connect(launchToken, 'owner').catch(() => {})
    }

    return () => {
      window.removeEventListener('online', onOnline)
      window.removeEventListener('offline', onOffline)
      document.removeEventListener('visibilitychange', onVisibility)
      window.removeEventListener('chat-native-open-session', onOpenSession)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [snap.previewImageUrl, snap.artifactDrawer.open, settingsOpen, agentPanelsOpen, mobileDrawerOpen])

  // Follow latest message smoothly when streaming or updating turns
  useEffect(() => {
    const el = scrollRef.current
    if (!el || !followBottom) return
    el.scrollTop = el.scrollHeight
  }, [snap.turns, followBottom])

  const currentSession = snap.sessions.find(s => s.id === snap.currentSessionId)
  const chatTitle = currentSession?.title || '新的开始'
  const connLabel = snap.offline
    ? '网络离线 · 状态将在恢复后同步'
    : snap.transport.phase === 'reconnecting'
      ? '正在重新连接 · 不会重复提交'
      : snap.isLoading
        ? '正在读取会话'
        : snap.isStreaming
          ? '正在回复 · 可直接输入补充提示'
          : snap.config?.demo
            ? '本地演示'
            : ''

  const selectedModelOption = snap.modelState.models.find(m => m.id === snap.modelState.model)
  const nativeShell = typeof navigator !== 'undefined' && /ChatAgentAndroid\//.test(navigator.userAgent)
  const hostControlVisible = Boolean(
    snap.config?.device_admin &&
    snap.hostTools?.configured &&
    !snap.hostTools?.auto_grant &&
    snap.currentSessionId,
  )
  const hostGranted = Boolean(
    snap.currentSessionId &&
    snap.hostTools &&
    (snap.hostTools.sessions.includes(snap.currentSessionId) ||
      snap.hostTools.env_sessions.includes(snap.currentSessionId)),
  )

  const handleCopy = (text: string) => {
    if (!text) return
    navigator.clipboard?.writeText(text).catch(() => {
      chatStore.setNotice('请选中文字后复制。')
    })
  }

  const queuedTurns = (snap.history?.turns || []).filter(t => t.status === 'queued')
  const showQueueBar = Boolean(
    queuedTurns.length ||
    snap.pendingSubmission ||
    snap.history?.queue_paused ||
    snap.history?.recovery,
  )

  return (
    <>
      {!snap.authenticated && (
        <AuthOverlay
          onConnected={(token, kind) => chatStore.connect(token, kind)}
          registerRenewHook={renew =>
            chatStore.setDeviceAuthHooks({
              renew,
              onUnauthorized: () => chatStore.setNotice('会话已过期，请重新连接。'),
            })
          }
        />
      )}

      <LayoutShell
        sessions={snap.sessions}
        currentSessionId={snap.currentSessionId}
        sessionFilter={snap.sessionFilter}
        onSessionFilterChange={v => chatStore.setSessionFilter(v)}
        onSelectSession={id => void chatStore.selectSession(id)}
        onDeleteSession={item => void chatStore.deleteSession(item)}
        onNewChat={() => void chatStore.newChat()}
        onResetChat={() => void chatStore.resetCurrentSession()}
        onOpenSettings={() => setSettingsOpen(true)}
        onOpenAgentPanels={() => setAgentPanelsOpen(true)}
        pendingBadgeCount={snap.pendingMemoryCount}
        sidebarCollapsed={sidebarCollapsed}
        onToggleSidebarCollapsed={() => {
          setSidebarCollapsed(prev => {
            const next = !prev
            try {
              localStorage.setItem('chat-rail', next ? '1' : '0')
            } catch {
              // Ignore
            }
            return next
          })
        }}
        mobileDrawerOpen={mobileDrawerOpen}
        onSetMobileDrawerOpen={setMobileDrawerOpen}
        chatTitle={chatTitle}
        connectionLabel={connLabel}
        isDemo={Boolean(snap.config?.demo)}
        isOffline={snap.offline}
        navigationLocked={snap.isLoading || snap.isStreaming || snap.isSubmitting || snap.isCompacting}
        showScrollLatest={!followBottom && snap.turns.length > 0}
        onScrollLatest={() => {
          setFollowBottom(true)
          if (scrollRef.current) {
            scrollRef.current.scrollTop = scrollRef.current.scrollHeight
          }
        }}
        scrollContainerRef={scrollRef}
        onConversationScroll={() => {
          const el = scrollRef.current
          if (!el) return
          const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 96
          if (atBottom !== followBottom) setFollowBottom(atBottom)
        }}
        artifactDrawer={snap.artifactDrawer}
        onCloseArtifactDrawer={() => chatStore.closeArtifactDrawer()}
        composer={
          <>
            {snap.notice && (
              <div className={appCss.noticeBar} role="status">
                <span>{snap.notice}</span>
                <button type="button" onClick={() => chatStore.setNotice('')}>×</button>
              </div>
            )}

            {showQueueBar && (
              <div className={appCss.queueBar} role="region" aria-label="消息队列与恢复">
                {snap.history?.queue_paused && (
                  <div className={appCss.queueRow}>
                    <span>会话已暂停</span>
                    <button type="button" onClick={() => void chatStore.resumePausedQueue()}>继续队列</button>
                  </div>
                )}
                {snap.history?.recovery && (
                  <div className={appCss.queueRow}>
                    <span>已保存第 {snap.history.recovery.step} 步，可继续未完任务</span>
                    <button type="button" onClick={() => void chatStore.recoverCheckpoint()}>继续已保存的任务</button>
                  </div>
                )}
                {snap.pendingSubmission && snap.pendingSubmission.phase !== 'submitting' && (
                  <div className={appCss.queueRow}>
                    <span>
                      {snap.pendingSubmission.phase === 'rejected' ? '发送未成功' : '提交状态待确认'}：
                      {snap.pendingSubmission.content.slice(0, 60)}
                    </span>
                    <div className={appCss.queueActions}>
                      <button type="button" onClick={() => void chatStore.retryPendingSubmission()}>
                        {snap.pendingSubmission.phase === 'rejected' ? '重试提交' : '用同一标识确认'}
                      </button>
                      {snap.pendingSubmission.phase === 'rejected' && (
                        <button type="button" onClick={() => chatStore.dismissRejectedSubmissionToDraft()}>
                          放回输入框
                        </button>
                      )}
                    </div>
                  </div>
                )}
                {queuedTurns.map(q => (
                  <div key={q.id} className={appCss.queueRow}>
                    <span>待发送：{q.content.slice(0, 60)}</span>
                    <button type="button" onClick={() => void chatStore.withdrawQueuedTurn(q.id)}>撤回</button>
                  </div>
                ))}
              </div>
            )}

            <ComposerDock
              value={snap.draftText}
              onChange={v => chatStore.setDraftText(v)}
              isStreaming={snap.isStreaming}
              isSubmitting={snap.isSubmitting}
              isStopping={snap.isStopping}
              disabled={!snap.authenticated || snap.isLoading || snap.isCompacting}
              canSend={Boolean(snap.modelState.model) && !snap.pendingSubmission}
              modelState={snap.modelState}
              onSelectModelThinking={(model, thinking) => chatStore.selectModelThinking(model, thinking)}
              drafts={snap.draftImages.map(d => ({ id: d.id, url: d.url }))}
              imageHint={snap.imageHint}
              canPickImages={Boolean(selectedModelOption?.vision)}
              canPickCamera={!nativeShell && typeof window !== 'undefined' && window.matchMedia('(pointer: coarse)').matches && Boolean(selectedModelOption?.vision)}
              canPickCourseware={Boolean(snap.config)}
              hostWorkspaceEnabled={hostControlVisible ? hostGranted : null}
              hostWorkspaceLabel={snap.hostTools?.scope_label ? `${snap.hostTools.scope_label}运维` : '服务器运维'}
              onToggleHostWorkspace={() => void chatStore.toggleHostTools()}
              onPickImages={files => void chatStore.addImageFiles(files)}
              onPickCamera={files => void chatStore.addImageFiles(files)}
              onRemoveDraft={id => chatStore.removeImageDraft(id)}
              onOpenCourseware={() => setAgentPanelsOpen(true)}
              onSend={() => {
                setFollowBottom(true)
                void chatStore.sendTurn()
              }}
              onSupplement={text => {
                setFollowBottom(true)
                void chatStore.sendTurn({ supplement: true, contentOverride: text })
              }}
              onStop={() => void chatStore.stopStreaming()}
            />
          </>
        }
      >
        {snap.turns.length === 0 ? (
          <div className={appCss.welcome}>
            <img src="/icon-192.png" width={52} height={52} alt="" />
            <h1>你好，今天想聊些什么？</h1>
            <p>一个想法、一段代码，或者一个还没想清楚的问题。从这里开始，慢慢聊。</p>
            <div className={appCss.suggestions}>
              {SUGGESTIONS.map(item => (
                <button
                  key={item.title}
                  type="button"
                  className={appCss.suggestionBtn}
                  disabled={!snap.authenticated || snap.isStreaming}
                  onClick={() => {
                    setFollowBottom(true)
                    void chatStore.sendTurn({ contentOverride: item.prompt })
                  }}
                >
                  <span className={appCss.suggestionIcon} aria-hidden="true">{item.icon}</span>
                  <strong>{item.title}</strong>
                  <small>{item.sub}</small>
                </button>
              ))}
            </div>
          </div>
        ) : (
          <div className={appCss.turnsList} role="log" aria-label="对话记录">
            {snap.turns.map((turn, idx) => (
              <MessageTurn
                key={turn.key}
                turn={turn}
                loadImageUrl={chatStore.loadImageUrl}
                onPreviewImage={url => chatStore.setPreviewImageUrl(url)}
                onCopy={handleCopy}
                onRegenerate={() => {
                  // Find preceding user turn text to re-run
                  const prevUser = [...snap.turns.slice(0, idx)].reverse().find(t => t.role === 'user')
                  if (prevUser?.text) {
                    setFollowBottom(true)
                    void chatStore.sendTurn({ contentOverride: prevUser.text })
                  }
                }}
                onDeleteTurn={() => {
                  if (turn.deleteTurnId) void chatStore.purgeTurn(turn.deleteTurnId)
                }}
                onOpenArtifact={artifact => void chatStore.openArtifact(artifact)}
                onOpenUrl={url => chatStore.openUrlInDrawer(url)}
                onOpenCoursewareExcerpt={excerpt => chatStore.openCoursewareExcerptDrawer(excerpt)}
                onOpenWorkspaceFile={file => void chatStore.openArtifact({ name: file.name, download: file.download_url })}
                onLookupOperation={(name, opId) => void chatStore.lookupOperationInDrawer(name, opId)}
                onInspectOutput={(title, content) => chatStore.openTextInDrawer(title, content)}
                getApprovalBinding={chatStore.getApprovalBinding}
              />
            ))}
          </div>
        )}
      </LayoutShell>

      <SettingsModal open={settingsOpen} onClose={() => setSettingsOpen(false)} />
      <AgentPanelsModal open={agentPanelsOpen} onClose={() => setAgentPanelsOpen(false)} />

      {snap.previewImageUrl && (
        <div
          className={modalCss.lightbox}
          role="dialog"
          aria-label="图片预览"
          onClick={e => {
            if (e.target === e.currentTarget) chatStore.setPreviewImageUrl('')
          }}
        >
          <button
            type="button"
            className={modalCss.lightboxClose}
            aria-label="关闭图片预览"
            onClick={() => chatStore.setPreviewImageUrl('')}
          >
            ×
          </button>
          <img src={snap.previewImageUrl} alt="放大的对话图片" />
        </div>
      )}
    </>
  )
}

const mountNode = document.getElementById('root')
if (mountNode) {
  createRoot(mountNode).render(<ChatApp />)
}
