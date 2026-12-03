import { CommandPalette, type LibraryMatch } from '../components/CommandPalette.tsx'
import { ModelThinking } from '../model-thinking/ModelThinking.tsx'
import { ContextPanel } from '../components/ContextPanel.tsx'
import { useEffect, useMemo, useRef, useState } from 'react'
import { createRoot } from 'react-dom/client'
import '../styles/tokens.css'
import '../styles/base.css'
import '../dsh/input-modality.ts'
import { ActivitiesPanel } from '../components/sections/ActivitiesPanel.tsx'
import { CareSection } from '../components/sections/CareSection.tsx'
import { CoursewareView } from '../components/sections/CoursewareView.tsx'
import { InboxTasksPanel } from '../components/sections/InboxTasksPanel.tsx'
import { AuthOverlay } from '../components/AuthOverlay.tsx'
import { ComposerDock } from '../components/ComposerDock.tsx'
import { LayoutShell } from '../components/LayoutShell.tsx'
import { MessageTurn } from '../components/MessageTurn.tsx'
import { PersistentSurfaceCard, PresentationView } from '../components/PresentationView.tsx'
import { applyThemePreference, readThemePreference, SettingsModal } from '../components/SettingsModal.tsx'
import modalCss from '../components/Modals.module.css'
import { chatStore, useChatStore } from '../store/chatStore.ts'
import type { PresentationEffect } from '../types/events.ts'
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
    const stored = localStorage.getItem('chat-rail')
    if (stored === '0' || stored === '1') return stored === '1'
  } catch {
    // Use the responsive default when preferences are unavailable.
  }
  return matchMedia('(768px <= width < 1280px)').matches
}

const LIBRARY = [
  ['tasks', '待办', InboxTasksPanel], ['activities', '共同活动', ActivitiesPanel],
  ['courseware', '课件', CoursewareView], ['care', '关怀', CareSection],
] as const

function compactUsageTokens(value: number): string {
  if (!Number.isFinite(value) || value <= 0) return ''
  if (value >= 1e6) return `${(value / 1e6).toFixed(1).replace(/\.0$/, '')}M`
  if (value >= 1e3) return `${(value / 1e3).toFixed(1).replace(/\.0$/, '')}K`
  return String(value)
}

function ChatApp() {
  const snap = useChatStore()
  const [sidebarCollapsed, setSidebarCollapsed] = useState(readRailCollapsed)
  const [mobileDrawerOpen, setMobileDrawerOpen] = useState(false)
  const [commandOpen, setCommandOpen] = useState(false)
  const [settingsOpen, setSettingsOpen] = useState(false)
  const [libraryTab, setLibraryTab] = useState<(typeof LIBRARY)[number][0] | null>(null)
  const [libraryTarget, setLibraryTarget] = useState<LibraryMatch | undefined>()
  const [memoryTarget, setMemoryTarget] = useState<LibraryMatch | undefined>()
  const [historyTarget, setHistoryTarget] = useState<LibraryMatch | undefined>()
  const LibrarySection = LIBRARY.find(([id]) => id === libraryTab)?.[2]
  const [followBottom, setFollowBottom] = useState(true)
  const [updateReady, setUpdateReady] = useState(false)
  const [updating, setUpdating] = useState(false)
  const shellWorker = useRef<ServiceWorkerRegistration>()
  const scrollRef = useRef<HTMLDivElement | null>(null)
  const dismissTopLayerRef = useRef<() => boolean>(() => false)

  useEffect(() => {
    if (historyTarget?.id !== snap.currentSessionId || !historyTarget.anchor) return
    const element = document.getElementById(`chat-message-${historyTarget.anchor}`)
    if (!element) return
    element.scrollIntoView({ block: 'center' })
    element.focus({ preventScroll: true })
    setHistoryTarget(undefined)
  }, [historyTarget, snap.currentSessionId, snap.turns])

  const openSearchResult = (result: LibraryMatch) => {
    if (result.kind === 'session') {
      setFollowBottom(false)
      void chatStore.selectSession(result.id).then(() => setHistoryTarget(result))
    } else if (result.kind === 'memory') {
      setMemoryTarget(result)
      setSettingsOpen(true)
    } else {
      chatStore.closeArtifactDrawer()
      setLibraryTarget(result)
      setLibraryTab('courseware')
    }
  }

  dismissTopLayerRef.current = () => {
    if (commandOpen) { setCommandOpen(false); return true }
    if (snap.previewImageUrl) {
      chatStore.setPreviewImageUrl('')
      return true
    }
    if (settingsOpen) {
      document.querySelector<HTMLButtonElement>('[aria-label="关闭设置"]')?.click()
      return true
    }
    const menu = document.querySelector<HTMLDialogElement>('dialog[open]')
    if (menu) { menu.close(); return true }
    if (document.querySelector('[data-inspector="true"]')) {
      window.dispatchEvent(new Event('chat-close-inspector')); return true
    }
    if (mobileDrawerOpen) {
      setMobileDrawerOpen(false)
      return true
    }
    return false
  }

  useEffect(() => {
    const viewport = window.visualViewport
    const syncViewport = () => {
      const mobile = matchMedia('(max-width: 767px)').matches
      const height = mobile && viewport?.scale === 1 ? Math.floor(Math.min(innerHeight, viewport.height)) : 0
      if (height > 0) document.documentElement.style.setProperty('--ca-viewport-height', `${height}px`)
      else document.documentElement.style.removeProperty('--ca-viewport-height')
    }
    const rail = matchMedia('(768px <= width < 1280px)')
    const syncRail = () => setSidebarCollapsed(readRailCollapsed())
    viewport?.addEventListener('resize', syncViewport)
    window.addEventListener('resize', syncViewport)
    rail.addEventListener('change', syncRail)
    syncViewport()
    return () => {
      viewport?.removeEventListener('resize', syncViewport)
      window.removeEventListener('resize', syncViewport)
      rail.removeEventListener('change', syncRail)
      document.documentElement.style.removeProperty('--ca-viewport-height')
    }
  }, [])

  useEffect(() => {
    applyThemePreference(readThemePreference())
    if ('serviceWorker' in navigator && window.isSecureContext && !/ChatAgentAndroid\//.test(navigator.userAgent)) {
      void navigator.serviceWorker.register('/sw.js').then(registration => {
        shellWorker.current = registration
        if (registration.waiting) setUpdateReady(true)
        registration.addEventListener('updatefound', () => {
          const worker = registration.installing
          worker?.addEventListener('statechange', () => {
            if (worker.state === 'installed' && navigator.serviceWorker.controller) setUpdateReady(true)
          })
        })
      }).catch(() => {})
    }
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
    const onKeyDown = (event: KeyboardEvent) => {
      if ((event.ctrlKey || event.metaKey) && !event.altKey && !document.querySelector('dialog[open], [aria-modal="true"]')) {
        if (event.key.toLowerCase() === 'k') { event.preventDefault(); setCommandOpen(true); return }
        if (event.key.toLowerCase() === 'b') { event.preventDefault(); setSidebarCollapsed(prev => { const next=!prev; try{localStorage.setItem('chat-rail',next?'1':'0')}catch{} return next }); return }
      }
      if (event.key === 'Escape' && dismissTopLayerRef.current()) {
        event.preventDefault()
      }
    }
    window.addEventListener('online', onOnline)
    window.addEventListener('offline', onOffline)
    document.addEventListener('visibilitychange', onVisibility)
    window.addEventListener('chat-native-open-session', onOpenSession)
    window.addEventListener('keydown', onKeyDown)

    // Register global Android back-gesture dismissal hook once
    const win = window as unknown as { chatDismissTopLayer?: () => boolean }
    win.chatDismissTopLayer = () => dismissTopLayerRef.current()

    return () => {
      window.removeEventListener('online', onOnline)
      window.removeEventListener('offline', onOffline)
      document.removeEventListener('visibilitychange', onVisibility)
      window.removeEventListener('chat-native-open-session', onOpenSession)
      window.removeEventListener('keydown', onKeyDown)
      delete win.chatDismissTopLayer
    }
  }, [])

  // Follow latest message smoothly when streaming or updating turns
  useEffect(() => {
    const el = scrollRef.current
    if (!el || !followBottom) return
    el.scrollTop = el.scrollHeight
  }, [snap.turns, snap.surfaces, followBottom])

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

  const handleSurfaceEffect = (effect: PresentationEffect) => {
    if (effect.type === 'insert_draft' && effect.text) {
      chatStore.setDraftText([chatStore.getSnapshot().draftText, effect.text].filter(Boolean).join('\n\n'))
      chatStore.setNotice('已填入草稿')
    } else if (effect.type === 'copy' && effect.text) {
      handleCopy(effect.text)
      chatStore.setNotice('已复制到剪贴板。')
    } else if (effect.type === 'toast' && effect.text) {
      chatStore.setNotice(effect.text)
    } else if (effect.type === 'open_https' && effect.url) {
      chatStore.openUrlInDrawer(effect.url)
    } else if (effect.type === 'refresh') {
      void chatStore.refreshHistory()
      void chatStore.refreshSurfaces()
    }
  }

  const refreshShell = async () => {
    setUpdating(true)
    const registration = shellWorker.current
    if (registration?.waiting) {
      navigator.serviceWorker.addEventListener('controllerchange', () => location.reload(), { once: true })
      registration.waiting.postMessage('apply-shell-update')
      return
    }
    if (registration) await registration.unregister().catch(() => false)
    location.reload()
  }

  const usageBadge = useMemo(() => {
    const turns = snap.history?.turns || []
    let steps = 0
    let input = 0
    let cacheRead = 0
    let cacheWrite = 0
    let output = 0
    let total = 0
    let decodeMs = 0
    let latestPrompt = 0
    let contextWindow = 0
    for (const t of turns) {
      const stats = t.stats
      if (!stats) continue
      const u = stats.usage || {}
      steps += stats.steps || 0
      input += u.input_tokens || 0
      cacheRead += u.cache_read_tokens || 0
      cacheWrite += u.cache_write_tokens || 0
      output += u.output_tokens || 0
      const billed = (u.input_tokens || 0) + (u.cache_read_tokens || 0) + (u.cache_write_tokens || 0)
      total += u.total_tokens || billed + (u.output_tokens || 0)
      decodeMs += stats.decode_ms || 0
      if (stats.latest_prompt_tokens) latestPrompt = stats.latest_prompt_tokens
      if (stats.context_window) contextWindow = stats.context_window
    }
    if (!steps && !total) return undefined
    const parts: string[] = [`${steps} 步`]
    if (total > 0) parts.push(`${compactUsageTokens(total)} tok`)
    const billed = input + cacheRead + cacheWrite
    if (billed > 0) parts.push(`缓存 ${Math.round((cacheRead / billed) * 100)}%`)
    if (decodeMs > 0 && output > 0) {
      const rate = output / (decodeMs / 1000)
      parts.push(`${rate >= 10 ? Math.round(rate) : rate.toFixed(1)} tok/s`)
    }
    if (latestPrompt > 0 && contextWindow > 0) {
      parts.push(`上下文 ${Math.min(100, Math.round((latestPrompt / contextWindow) * 100))}%`)
    }
    return <span className={appCss.usagePill}>{parts.join(' · ')}</span>
  }, [snap.history?.turns])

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
        onOpenLibrary={() => { chatStore.closeArtifactDrawer(); setLibraryTarget(undefined); setLibraryTab('tasks') }}
        onCloseLibrary={() => { setLibraryTab(null); setLibraryTarget(undefined) }}
        library={snap.authenticated && LibrarySection && <>
          <nav className={modalCss.settingsPages} aria-label="资料分类">
            <div className={modalCss.row}>
              {LIBRARY.map(([id, label]) => <button key={id} type="button" aria-pressed={id === libraryTab}
                onClick={() => { setLibraryTarget(undefined); setLibraryTab(id) }}>{label}</button>)}
            </div>
          </nav>
          <div className={modalCss.libraryBody}>
            {libraryTab === 'courseware'
              ? <CoursewareView key={`courseware:${libraryTarget?.id || snap.roleID}`} roleId={libraryTarget?.role_id || snap.roleID || 'companion'}
                  initialDocument={libraryTarget?.id} initialOffset={libraryTarget?.offset} />
              : <LibrarySection key={`${snap.roleID}:${libraryTab}`} roleId={snap.roleID || 'companion'} />}
          </div>
        </>}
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
        modelSelector={<ModelThinking state={snap.modelState} disabled={!snap.authenticated || snap.isSubmitting} onSelect={(model, thinking) => chatStore.selectModelThinking(model, thinking)} />}
        contextPanel={<ContextPanel />}
        onExportChat={() => {
          const text = snap.turns.map(turn => `## ${turn.role === 'user' ? '我' : '助手'}\n\n${turn.text || ''}`).join('\n\n')
          const bridge = (window as unknown as {ChatAndroidExports?: {saveText: (text:string,name:string)=>boolean}}).ChatAndroidExports
          if (bridge?.saveText(text, 'chat-agent.md')) return
          const url = URL.createObjectURL(new Blob([text], {type:'text/markdown;charset=utf-8'}))
          const a = document.createElement('a'); a.href=url; a.download='chat-agent.md'; a.click(); setTimeout(()=>URL.revokeObjectURL(url),1000)
        }}
        onCompactChat={() => { void chatStore.compactCurrentSession().then(() => chatStore.setNotice('上下文已整理。')).catch(error => chatStore.setNotice(error.message)) }}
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
            {(updateReady || (snap.config?.version && snap.config.version !== __CA_RELEASE__)) && (
              <div className={appCss.noticeBar} role="status">
                <span>界面已更新</span>
                <button type="button" disabled={updating || snap.isStreaming || snap.isSubmitting || Boolean(snap.draftText || snap.draftImages.length)}
                  onClick={() => void refreshShell()}>{updating ? '正在刷新…' : '刷新界面'}</button>
              </div>
            )}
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
              canVoiceInput={nativeShell}
              onVoiceInput={() => {
                const session = snap.currentSessionId
                const voice = (window as unknown as {ChatAndroidVoice?: {recognize:()=>Promise<{text?:string;available?:boolean;canceled?:boolean}>}}).ChatAndroidVoice
                if(!voice){chatStore.setNotice('语音服务尚未就绪，可使用键盘语音输入。');return}
                void voice.recognize().then(result=>{if(result.text && chatStore.getSnapshot().currentSessionId === session)chatStore.setDraftText(result.text)}).catch(error=>chatStore.setNotice(error.message))
              }}
              canPickImages={Boolean(selectedModelOption?.vision)}
              canPickCamera={!nativeShell && typeof window !== 'undefined' && window.matchMedia('(pointer: coarse)').matches && Boolean(selectedModelOption?.vision)}
              canPickCourseware={Boolean(snap.config)}
              hostWorkspaceEnabled={hostControlVisible ? hostGranted : null}
              hostWorkspaceLabel={snap.hostTools?.scope_label ? `${snap.hostTools.scope_label}运维` : '服务器运维'}
              onToggleHostWorkspace={() => void chatStore.toggleHostTools()}
              onPickImages={files => void chatStore.addImageFiles(files)}
              onPickCamera={files => void chatStore.addImageFiles(files)}
              onRemoveDraft={id => chatStore.removeImageDraft(id)}
              onOpenCourseware={() => {
                chatStore.closeArtifactDrawer()
                setLibraryTarget(undefined)
                setLibraryTab('courseware')
              }}
              {...(usageBadge ? { usageBadge } : {})}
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
              <div key={turn.key} className={appCss.turnBlock}
                data-buffered={idx < snap.turns.length - 24 && !turn.isStreaming ? 'true' : undefined}>
              {turn.messageIds?.map(id => <span key={id} id={`chat-message-${id}`} className={appCss.historyAnchor} tabIndex={-1} />)}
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
                onFillDraft={text => chatStore.setDraftText(text)}
                getApprovalBinding={chatStore.getApprovalBinding}
              />
              {turn.role === 'assistant' && !turn.isStreaming && snap.surfaces.filter(surface =>
                surface.view.turn_id && turn.key === `${snap.currentSessionId}:turn:${surface.view.turn_id}`).map(surface => (
                <section key={surface.id} className={appCss.turnSurface} aria-label={surface.view.title || '回复互动卡片'}>
                  {surface.view.surface !== 'strip' && surface.view.title && <strong>{surface.view.title}</strong>}
                  <PresentationView view={surface.view} onEffect={handleSurfaceEffect}
                    openDiff={(title, text) => chatStore.openTextInDrawer(title, text, '', '变更预览')}
                    canOpenArtifact={ref => Boolean(turn.artifacts?.some(artifact => artifact.ref === ref && artifact.download))}
                    openDiffArtifact={(title, _text, ref) => {
                      const artifact = turn.artifacts?.find(item => item.ref === (ref || title) && item.download)
                      if (artifact) void chatStore.openArtifact(artifact)
                    }} />
                </section>
              ))}
              </div>
            ))}
          </div>
        )}
        {snap.surfaces.some(surface => !surface.view.turn_id) && (
          <section className={appCss.surfacesStack} aria-label="会话固定面板">
            {snap.surfaces.filter(surface => !surface.view.turn_id).map(surface => (
              <PersistentSurfaceCard
                key={`${surface.id}:${surface.revision}`}
                item={surface}
                onDelete={(id, rev) => chatStore.deleteSurface(id, rev)}
                onEffect={handleSurfaceEffect}
              />
            ))}
          </section>
        )}
      </LayoutShell>

      <CommandPalette open={commandOpen} onClose={()=>setCommandOpen(false)} onSettings={()=>setSettingsOpen(true)} onResult={openSearchResult} />
      <SettingsModal open={settingsOpen} onClose={() => { setSettingsOpen(false); setMemoryTarget(undefined) }} memoryTarget={memoryTarget} />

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
