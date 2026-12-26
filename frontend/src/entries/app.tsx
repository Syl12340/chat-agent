import { CommandPalette, type LibraryMatch } from '../components/CommandPalette.tsx'
import { ModelThinking } from '../model-thinking/ModelThinking.tsx'
import { ContextPanel } from '../components/ContextPanel.tsx'
import { AdaptiveMenu } from '../components/AdaptiveMenu.tsx'
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createRoot } from 'react-dom/client'
import '../styles/tokens.css'
import '../styles/base.css'
import '../dsh/input-modality.ts'
import { ActivitiesPanel } from '../components/sections/ActivitiesPanel.tsx'
import { CareSection } from '../components/sections/CareSection.tsx'
import { CoursewareView } from '../components/sections/CoursewareView.tsx'
import { InboxTasksPanel } from '../components/sections/InboxTasksPanel.tsx'
import { JobBoard } from '../components/WorkspaceJobs.tsx'
import { MenuIcon } from '../components/MenuIcon.tsx'
import { AuthOverlay } from '../components/AuthOverlay.tsx'
import { ComposerDock } from '../components/ComposerDock.tsx'
import { WorkbenchPanel } from '../components/Workbench.tsx'
import { pinWorkbench, wideWorkbench } from '../store/workbench.ts'
import { LayoutShell } from '../components/LayoutShell.tsx'
import { MessageTurn } from '../components/MessageTurn.tsx'
import { extractImageJobId } from '../components/toolMeta.ts'
import { PersistentSurfaceCard, PresentationView } from '../components/PresentationView.tsx'
import { detachedSurfaces } from '../components/surfaceAttachment.ts'
import { applyThemePreference, readThemePreference, SettingsModal } from '../components/SettingsModal.tsx'
import { StatusCapsuleView } from '../components/StatusCapsule.tsx'
import { countPendingApprovals, statusCapsule } from '../components/statusCapsule.ts'
import { resolveVoiceMode, startWebSpeech, webSpeechAvailable } from '../components/voiceInput.ts'
import { jobBoardUrl } from '../components/jobBoard.ts'
import modalCss from '../components/Modals.module.css'
import { chatStore, useChatStore } from '../store/chatStore.ts'
import type { PresentationEffect, PersistentSurfaceItem } from '../types/events.ts'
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
  ['tasks', '待办', InboxTasksPanel], ['jobs', '作业', JobBoard], ['activities', '共同活动', ActivitiesPanel],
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
  const detached = detachedSurfaces(snap.turns, snap.surfaces)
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
  const reading = useRef(new Map<string, { top: number; anchor?: string; offset: number; follow: boolean }>())
  const activeReading = useRef<string | null>(null)
  const expandedTurns = useRef(new Set<string>())
  const backgroundActive = snap.authenticated && snap.sessions.some(s => s.id !== snap.currentSessionId && s.active)
  useEffect(() => {
    if (!snap.authenticated) expandedTurns.current.clear()
    if (!backgroundActive) return
    let running = false
    const timer = window.setInterval(() => {
      if (document.hidden || running) return
      running = true
      void chatStore.refreshSessions().catch(() => {}).finally(() => { running = false })
    }, 6000)
    return () => window.clearInterval(timer)
  }, [backgroundActive, snap.authenticated])
  // The capsule only reports what is already true: a tiny poll keeps the
  // background-job count the same one the job board would show.
  const [activeJobs, setActiveJobs] = useState(0)
  useEffect(() => {
    if (!snap.authenticated || !snap.token) { setActiveJobs(0); return }
    let cancelled = false
    let busy = false
    const poll = async () => {
      if (busy || document.hidden) return
      busy = true
      try {
        const page = await chatStore.client.json<{ items?: unknown[] }>(jobBoardUrl(true, '', 5))
        if (!cancelled) setActiveJobs(Array.isArray(page?.items) ? page.items.length : 0)
      } catch {
        // Keep the last confirmed count; the capsule is only a hint.
      } finally {
        busy = false
      }
    }
    void poll()
    const timer = window.setInterval(() => { void poll() }, 15000)
    return () => { cancelled = true; window.clearInterval(timer) }
  }, [snap.authenticated, snap.token, snap.currentSessionId])
  const pendingApprovals = useMemo(() => countPendingApprovals(snap.turns), [snap.turns])
  const capsule = statusCapsule({
    isStreaming: snap.isStreaming || snap.isSubmitting,
    transportPhase: snap.transport?.phase,
    approvalPending: pendingApprovals,
    activeJobs,
  })
  const [voiceListening, setVoiceListening] = useState(false)
  const voiceSessionRef = useRef<{ stop: () => void } | null>(null)
  useEffect(() => () => { voiceSessionRef.current?.stop(); voiceSessionRef.current = null }, [])
  const dismissTopLayerRef = useRef<() => boolean>(() => false)

  useEffect(() => {
    if (historyTarget?.id !== snap.currentSessionId || !historyTarget.anchor) return
    const element = document.getElementById(`chat-message-${historyTarget.anchor}`)
    if (!element) return
    setFollowBottom(false)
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
      const available = height || innerHeight
      const lines = available <= 320 ? 1 : available <= 480 ? 2 : available <= 690 ? 4 : 6
      document.documentElement.style.setProperty('--ca-compose-lines', String(lines))
      document.documentElement.toggleAttribute('data-short-viewport', available <= 480)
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
      document.documentElement.style.removeProperty('--ca-compose-lines')
      document.documentElement.removeAttribute('data-short-viewport')
      document.documentElement.style.removeProperty('--ca-viewport-height')
    }
  }, [])

  useEffect(() => {
    // Only an uncommitted edit (composer draft, image or a registered editor
    // such as the result copy) asks the browser to confirm leaving the page.
    const leaveWarning = (event: BeforeUnloadEvent) => {
      if (!chatStore.hasUnsavedWork()) return
      event.preventDefault()
      event.returnValue = ''
    }
    window.addEventListener('beforeunload', leaveWarning)
    return () => window.removeEventListener('beforeunload', leaveWarning)
  }, [])

  useEffect(() => {
    applyThemePreference(readThemePreference())
    if ('serviceWorker' in navigator && window.isSecureContext && !/ChatAgentAndroid\//.test(navigator.userAgent)) {
      let shellController: ServiceWorker | null = navigator.serviceWorker.controller
      let reloadingShell = false
      navigator.serviceWorker.addEventListener('controllerchange', () => {
        const next = navigator.serviceWorker.controller
        if (!shellController) {
          // The first controller only takes over an uncontrolled page; that is not an update.
          shellController = next
          return
        }
        if (reloadingShell || next === shellController) return
        if (chatStore.hasUnsavedWork()) {
          // A new shell is live, but reloading now would drop unsent text or images in
          // some session. Prompt instead; the user refreshes once the composer is clear.
          shellController = next
          setUpdateReady(true)
          return
        }
        // A newer worker now serves this page. Reload exactly once so a live draft never
        // mixes the previous JS and CSS with the new shell's assets.
        reloadingShell = true
        location.reload()
      })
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

  useLayoutEffect(() => {
    const el = scrollRef.current
    const sid = snap.currentSessionId
    if (!snap.authenticated) reading.current.clear()
    if (!el || !sid) { activeReading.current = null; return }
    if (activeReading.current !== sid) {
      activeReading.current = sid
      const saved = reading.current.get(sid)
      setFollowBottom(saved?.follow ?? true)
      if (saved && !saved.follow) {
        el.scrollTop = saved.top
        const anchor = saved.anchor && document.getElementById(saved.anchor)
        if (anchor) el.scrollTop += anchor.getBoundingClientRect().top - el.getBoundingClientRect().top - saved.offset
        return
      }
    } else if (!followBottom) return
    el.scrollTop = el.scrollHeight
  }, [snap.currentSessionId, snap.turns, snap.surfaces, followBottom, snap.authenticated])

  // The keyboard, attachments and the status row resize the reading viewport
  // even when there is no new turn. Follow only while the reader is at the end.
  useLayoutEffect(() => {
    const el = scrollRef.current
    const sid = snap.currentSessionId
    if (!el || !followBottom || !sid) return
    const observer = new ResizeObserver(() => {
      if (activeReading.current === sid && reading.current.get(sid)?.follow !== false) {
        el.scrollTop = el.scrollHeight
      }
    })
    observer.observe(el)
    return () => observer.disconnect()
  }, [snap.currentSessionId, followBottom])

  const currentSession = snap.sessions.find(s => s.id === snap.currentSessionId)
  const chatTitle = currentSession?.title || '新的开始'
  const connLabel = snap.offline
    ? '网络离线 · 状态将在恢复后同步'
    : snap.transport.phase === 'reconnecting'
      ? '正在重新连接 · 不会重复提交'
      : snap.isLoading
        ? '正在读取会话'
        : ''

  const selectedModelOption = snap.modelState.models.find(m => m.id === snap.modelState.model)
  const nativeShell = typeof navigator !== 'undefined' && /ChatAgentAndroid\//.test(navigator.userAgent)
  const voiceMode = resolveVoiceMode({ native: nativeShell, webSpeech: webSpeechAvailable() })
  const handleVoiceInput = () => {
    const session = snap.currentSessionId
    if (voiceMode === 'web') {
      if (voiceListening) { voiceSessionRef.current?.stop(); return }
      const started = startWebSpeech({
        onText: text => { if (chatStore.getSnapshot().currentSessionId === session) appendDraft(text) },
        onEnd: () => setVoiceListening(false),
        onError: message => chatStore.setNotice(message),
      })
      if (!started) { chatStore.setNotice('无法启动浏览器语音识别，请改用键盘语音输入。'); return }
      voiceSessionRef.current = started
      setVoiceListening(true)
      return
    }
    const voice = (window as unknown as { ChatAndroidVoice?: { recognize: () => Promise<{ text?: string; available?: boolean; canceled?: boolean }> } }).ChatAndroidVoice
    if (!voice) { chatStore.setNotice('语音服务尚未就绪，可使用键盘语音输入。'); return }
    void voice.recognize().then(result => {
      if (result.text && chatStore.getSnapshot().currentSessionId === session) appendDraft(result.text)
    }).catch(error => chatStore.setNotice(error.message))
  }
  const capsuleClick = () => {
    if (!capsule) return
    if (capsule.kind === 'running') {
      chatStore.closeArtifactDrawer()
      setLibraryTarget(undefined)
      setLibraryTab('jobs')
    } else if (capsule.kind === 'awaiting_approval') {
      document.querySelector('[data-tool-status="approval_required"]')?.scrollIntoView({ block: 'center', behavior: 'smooth' })
    }
  }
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

  const handleCopy = async (text: string) => {
    if (text && navigator.clipboard?.writeText) {
      try { await navigator.clipboard.writeText(text); return true } catch { /* manual selection below */ }
    }
    chatStore.setNotice('请选中文字后复制。')
    return false
  }

  const appendDraft = (text: string) => {
    chatStore.setDraftText([chatStore.getSnapshot().draftText, text].filter(Boolean).join('\n\n'))
  }

  const handleSurfaceEffect = (effect: PresentationEffect, item: PersistentSurfaceItem) => {
    if (effect.type === 'insert_draft' && effect.text) {
      chatStore.setDraftText([chatStore.getSnapshot().draftText, effect.text].filter(Boolean).join('\n\n'))
      chatStore.setNotice('已填入草稿')
    } else if (effect.type === 'copy' && effect.text) {
      void handleCopy(effect.text).then(ok => { if (ok) chatStore.setNotice('已复制到剪贴板。') })
    } else if (effect.type === 'toast' && effect.text) {
      chatStore.setNotice(effect.text)
    } else if (effect.type === 'open_https' && effect.url) {
      chatStore.openUrlInDrawer(effect.url)
    } else if (effect.type === 'refresh') {
      void chatStore.refreshHistory()
      void chatStore.refreshSurfaces()
    } else if (effect.type === 'replace_view' || effect.type === 'patch_view') {
      const sid = snap.currentSessionId
      const next = effect.type === 'patch_view' ? { ...item.view, ...effect.patch } : effect.view
      if (!sid || !next?.root || next.revision !== item.revision + 1 || (next.id && next.id !== item.id)) {
        chatStore.setNotice('卡片版本不匹配，请刷新后重试。')
        return
      }
      const url = '/api/sessions/' + encodeURIComponent(sid) + '/surfaces/' + encodeURIComponent(item.id)
      void chatStore.client.json(url, {
        method: 'PUT',
        body: JSON.stringify({ expected_revision: item.revision, view: { ...next, id: item.id, turn_id: item.view.turn_id } }),
      }).catch(() => {
        if (sid === chatStore.getSnapshot().currentSessionId) chatStore.setNotice('卡片未更新，正在重新获取最新版本。')
      }).finally(() => {
        if (sid === chatStore.getSnapshot().currentSessionId) void chatStore.refreshSurfaces(sid)
      })
    } else {
      chatStore.setNotice('当前版本暂不支持这项卡片操作。')
    }
  }

  const refreshShell = async () => {
    if (chatStore.hasUnsavedWork()) {
      chatStore.setNotice('还有未发送的草稿或图片，请先发送或清空后再刷新界面。')
      return
    }
    setUpdating(true)
    const registration = shellWorker.current
    if (registration?.waiting) {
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
  const waiting = snap.history?.active && snap.history.id === snap.currentSessionId ? snap.history.waiting : null
  const jobs = waiting?.pending_operations?.length ? waiting.pending_operations : waiting ? [{
    tool: waiting.waiting_tool, operation_id: waiting.pending_operation_id, status: waiting.receipt_status,
  }] : []
  const openJob = (job: typeof jobs[number]) =>
    void chatStore.lookupOperationInDrawer(job.tool, job.operation_id)
  const jobTitles: Record<string, string> = {
    workspace_env: '环境任务', workspace_shell: '沙箱命令', local_job_status: '电脑作业', web_script: '网页任务',
  }
  const jobItems = jobs.map(job => (
    <button type="button" data-close-menu="true" className={appCss.jobLink}
      key={job.tool + '/' + job.operation_id} onClick={() => openJob(job)}>
      <MenuIcon name={job.tool === 'web_script' ? 'jobs' : job.tool === 'local_job_status' ? 'devices' : 'sandbox'} />
      <span>{jobTitles[job.tool] || '后台作业'}<small>{job.operation_id}</small></span>
      <strong>{job.status === 'queued' ? '排队中' : job.status === 'cancel_requested' ? '正在取消' : job.status === 'running' ? '运行中' : '等待中'}</strong>
    </button>
  ))
  const updateBlocked = chatStore.hasUnsavedWork()
  const updateNotice = (updateReady || (snap.config?.version && snap.config.version !== __CA_RELEASE__)) && (
    <div className={appCss.noticeBar} role="status">
      <span>{updateBlocked ? '更新已就绪，保存后刷新' : '界面已更新'}</span>
      <button type="button" disabled={updating || snap.isStreaming || updateBlocked}
        onClick={() => void refreshShell()}>{updating ? '正在刷新…' : '刷新界面'}</button>
    </div>
  )
  const notice = snap.notice && (
    <div className={appCss.noticeBar} role="status">
      <span>{snap.notice}</span>
      <button type="button" aria-label="关闭提示" onClick={() => chatStore.setNotice('')}>×</button>
    </div>
  )
  const showQueueBar = Boolean(
    queuedTurns.length ||
    snap.pendingSubmission ||
    snap.history?.queue_paused ||
    snap.history?.recovery ||
    (waiting && (notice || updateNotice)) ||
    (notice && updateNotice),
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
        workbench={<WorkbenchPanel />}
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
          <nav className={modalCss.libraryTabs} aria-label="资料分类">
            {LIBRARY.map(([id, label]) => <button key={id} type="button" aria-pressed={id === libraryTab} aria-label={label}
              onClick={() => { setLibraryTarget(undefined); setLibraryTab(id) }}>
              <MenuIcon name={id} />{id === 'activities' ? '活动' : label}
            </button>)}
          </nav>
          <div className={modalCss.libraryBody}>
            {libraryTab === 'courseware'
              ? <CoursewareView key={`courseware:${libraryTarget?.id || snap.roleID}`} roleId={libraryTarget?.role_id || snap.roleID || 'companion'}
                  initialDocument={libraryTarget?.id} initialOffset={libraryTarget?.offset} />
              : <LibrarySection key={libraryTab === 'jobs' ? 'jobs' : `${snap.roleID}:${libraryTab}`} roleId={snap.roleID || 'companion'} />}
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
        navigationLocked={snap.isLoading || snap.isSubmitting || snap.isCompacting || snap.imageBusy}
        sessionBusy={snap.isStreaming}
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
          const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight <= 4
          const sid = snap.currentSessionId
          if (sid && sid === activeReading.current) {
            const top = el.getBoundingClientRect().top
            const anchor = atBottom ? null : document.elementFromPoint(el.getBoundingClientRect().left + el.clientWidth / 2, top + 18)
              ?.closest('[data-turn]')?.querySelector<HTMLElement>('[id^="chat-message-"]')
            reading.current.set(sid, { top: el.scrollTop, follow: atBottom, offset: anchor ? anchor.getBoundingClientRect().top - top : 0, ...(anchor ? { anchor: anchor.id } : {}) })
          }
          if (atBottom !== followBottom) setFollowBottom(atBottom)
        }}
        artifactDrawer={snap.artifactDrawer}
        onCloseArtifactDrawer={() => chatStore.closeArtifactDrawer()}
        composer={
          <>
            {!showQueueBar && (notice || updateNotice)}

            {waiting && !showQueueBar && (
              <div className={appCss.queueBar} role="region" aria-label="后台作业">
                {jobs.length > 1 ? (
                  <AdaptiveMenu key={snap.currentSessionId} label="等待中的作业" trigger={<>
                    <span>正在等待 {jobs.length} 项作业 · 自动继续</span>
                    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true"><path d="m6 15 6-6 6 6" /></svg>
                  </>}>{jobItems}</AdaptiveMenu>
                ) : <button type="button" onClick={() => { if (jobs[0]) openJob(jobs[0]) }}>
                  <span>{waiting.receipt_status === 'queued' ? '作业排队中' : '等待作业结果'} · 自动继续</span>
                  <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true"><path d="m9 6 6 6-6 6" /></svg>
                </button>}
              </div>
            )}
            {showQueueBar && (
              <div className={appCss.queueBar} role="region" aria-label="消息队列与恢复">
                <AdaptiveMenu key={snap.currentSessionId} label="消息队列" trigger={<>
                  <span className={notice ? appCss.attention : undefined} aria-live="polite">{[
                    notice ? '有新提示' : '',
                    snap.history?.queue_paused ? '已暂停' : snap.history?.recovery ? '任务待恢复' : '',
                    waiting ? `等待 ${jobs.length} 项作业` : '',
                    queuedTurns.length ? queuedTurns.length + ' 条待发' : '',
                    snap.pendingSubmission ? ({ submitting: '发送中', rejected: '未送达', uncertain: '待确认' })[snap.pendingSubmission.phase] : '',
                    updateNotice ? (updateBlocked ? '更新已就绪，保存后刷新' : '界面已更新') : '',
                  ].filter(Boolean).join(' · ')}</span>
                  <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true"><path d="m6 15 6-6 6 6" /></svg>
                </>}>
                {notice}
                {updateNotice}
                {jobItems}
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
                          {snap.pendingSubmission.regenerate_from ? '取消重答' : '放回输入框'}
                        </button>
                      )}
                    </div>
                  </div>
                )}
                {queuedTurns.map(q => (
                  <div key={q.id} className={appCss.queueRow}>
                    <span>{q.content || (!q.images?.length && '待发送的消息')}{q.images?.length ? ` · ${q.images.length} 张图片` : ''}</span>
                    <button type="button" onClick={() => void chatStore.withdrawQueuedTurn(q.id)}>撤回</button>
                  </div>
                ))}
                </AdaptiveMenu>
                {snap.history?.recovery ? (
                  <button type="button" onClick={() => void chatStore.recoverCheckpoint()}>继续第 {snap.history.recovery.step} 步</button>
                ) : snap.history?.queue_paused ? (
                  <button type="button" onClick={() => void chatStore.resumePausedQueue()}>继续</button>
                ) : null}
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
              canVoiceInput={voiceMode !== 'none'}
              onVoiceInput={handleVoiceInput}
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
              {...(capsule ? { statusPill: <StatusCapsuleView capsule={capsule} onClick={capsuleClick} /> } : {})}
              onSend={() => {
                setFollowBottom(true)
                void chatStore.sendTurn()
              }}
              onSupplement={() => {
                setFollowBottom(true)
                void chatStore.sendTurn({ supplement: true })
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
            {snap.moreSurfaces && <button className={appCss.earlier} type="button" onClick={() => void chatStore.refreshSurfaces(snap.currentSessionId, true)}>载入更早的互动卡片</button>}
            {snap.turns.map((turn, idx) => (
              <div key={turn.key} className={appCss.turnBlock} data-turn={turn.key}
                data-buffered={idx < snap.turns.length - 24 && !turn.isStreaming ? 'true' : undefined}>
              {turn.messageIds?.map(id => <span key={id} id={`chat-message-${id}`} className={appCss.historyAnchor} tabIndex={-1} />)}
              <MessageTurn
                key={turn.key}
                turn={turn}
                stepsOpen={expandedTurns.current.has(turn.key)}
                onStepsOpen={open => {
                  if (open) expandedTurns.current.add(turn.key)
                  else expandedTurns.current.delete(turn.key)
                }}
                loadImageUrl={chatStore.loadImageUrl}
                onPreviewImage={url => chatStore.setPreviewImageUrl(url)}
                onCopy={handleCopy}
                onRegenerate={() => {
                  if (turn.turnId && turn.sourceMessageId) {
                    setFollowBottom(true)
                    void chatStore.regenerateTurn(turn.turnId, turn.sourceMessageId)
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
                onCancelImageJob={tool => {
                  const jobId = extractImageJobId(tool)
                  if (jobId) void chatStore.cancelImageJob(jobId)
                }}
                onCheckImageJob={tool => {
                  const jobId = extractImageJobId(tool)
                  if (jobId) void chatStore.openImageJob(jobId)
                }}
                onInspectOutput={(title, content) => chatStore.openTextInDrawer(title, content)}
                onFillDraft={appendDraft}
                getApprovalBinding={chatStore.getApprovalBinding}
              />
              {turn.role === 'assistant' && !turn.isStreaming && snap.surfaces.filter(surface =>
                surface.view.turn_id && turn.turnId === surface.view.turn_id).map(surface => (
                <section key={surface.id + ':' + surface.revision} className={appCss.turnSurface} aria-label={surface.view.title || '回复互动卡片'}>
                  {surface.view.surface !== 'strip' && surface.view.title && <strong>{surface.view.title}</strong>}
                  <PresentationView view={surface.view} onEffect={effect => handleSurfaceEffect(effect, surface)}
                    onAction={input => chatStore.submitSurfaceAction(surface.id, surface.revision, input.action, input.payload, input.triggerTurn)}
                    openDiff={(title, text) => chatStore.openTextInDrawer(title, text, '', '变更预览')}
                    canOpenArtifact={ref => Boolean(turn.artifacts?.some(artifact => artifact.ref === ref && artifact.download))}
                    openDiffArtifact={(title, _text, ref) => {
                      const artifact = turn.artifacts?.find(item => item.ref === (ref || title) && item.download)
                      if (artifact) void chatStore.openArtifact(artifact)
                    }} />
                  {surface.view.surface === 'panel' && wideWorkbench() && (
                    <button type="button" onClick={() => pinWorkbench({ kind: 'surface', key: `surface:${surface.id}`, title: surface.view.title || '互动卡片', view: surface.view })}>固定到右侧</button>
                  )}
                </section>
              ))}
              </div>
            ))}
          </div>
        )}
        {detached.length > 0 && (
          <section className={appCss.surfacesStack} aria-label="会话面板与更早的互动卡片">
            {detached.map(surface => (
              <PersistentSurfaceCard
                key={`${surface.id}:${surface.revision}`}
                item={surface}
                onDelete={(id, rev) => chatStore.deleteSurface(id, rev)}
                onEffect={effect => handleSurfaceEffect(effect, surface)}
                onAction={input => chatStore.submitSurfaceAction(surface.id, surface.revision, input.action, input.payload, input.triggerTurn)}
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
