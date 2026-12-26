import { useSyncExternalStore } from 'react'
import type { CoursewareExcerptData } from '../components/toolMeta.ts'
import type { ApprovalBinding, ThoughtStepItem } from '../components/ThoughtActionPill.tsx'
import type { ApprovalResolution } from '../components/ApprovalCard.tsx'
import type { ArtifactDrawerState } from '../components/LayoutShell.tsx'
import type { MessageTurnModel } from '../components/MessageTurn.tsx'
import type { ModelOption, ModelState } from '../model-thinking/ModelThinking.tsx'
import type {
  ApprovalRequest,
  ArtifactItem,
  ChatMessage,
  HostToolsState,
  MediaImageRef,
  PersistentSurfaceItem,
  ProbeSSEEvent,
  SessionHistoryPayload,
  SessionInfo,
  ToolEvent,
  TurnRecord,
} from '../types/events.ts'
import { collectSources, sourceLocation, sourceURL } from './sources.ts'
import { setDeviceLoginPaused } from './deviceAuth.ts'
import {
  adoptTransportInfo,
  ApiError,
  createTransportState,
  SSEClient,
  type TransportState,
} from './sseClient.ts'

export interface ServerConfig {
  name?: string
  version?: string
  auth_method?: string
  device_id?: string
  device_admin?: boolean
  desktop_local?: boolean
  speech_enabled?: boolean
  model?: string
  demo?: boolean
  timeout_seconds?: number
  time_zone?: string
  web_fetch?: boolean
  web_search?: boolean
  image_generation?: boolean
  image_reason?: string
  transport?: {
    protocol_version?: number
    generation?: string
    capabilities?: string[]
    peer_id?: string
  }
}

export interface RoleInfo {
  id: string
  name: string
}

export interface ImageDraft {
  id: string
  blob: Blob
  url: string
  remoteId?: string
  sessionId?: string
}

export interface PendingSubmission {
  session: string
  request_id: string
  content: string
  mode: string
  phase: 'submitting' | 'rejected' | 'uncertain'
  status?: number | null
  model?: string
  thinking?: string
  image_ids?: string[]
  supplement?: boolean
  regenerate_from?: string
  source_message_id?: string
  preserveDraft?: boolean
}

function submissionBody(item: PendingSubmission): string {
  const { request_id, model, thinking, mode, content, image_ids, supplement, regenerate_from, source_message_id } = item
  return JSON.stringify({
    request_id, model, thinking,
    ...(regenerate_from ? { regenerate_from, source_message_id } : { content, mode, image_ids, supplement }),
  })
}

export interface ApprovalRecordState {
  resolution: ApprovalResolution
  submitting: boolean
  error: string
}

interface LiveStreamOverlay {
  sessionId: string
  text: string
  reasoning: string
  tools: ToolEvent[]
  compactionActive: boolean
  startedAt: number
}

export interface ChatSnapshot {
  token: string
  authKind: 'owner' | 'device' | ''
  authenticated: boolean
  config: ServerConfig | null
  transport: TransportState
  offline: boolean
  notice: string
  sessions: SessionInfo[]
  currentSessionId: string | null
  sessionFilter: string
  roles: RoleInfo[]
  roleID: string
  history: SessionHistoryPayload | null
  turns: MessageTurnModel[]
  modelState: ModelState
  hostTools: HostToolsState | null
  draftText: string
  draftImages: ImageDraft[]
  imageBusy: boolean
  imageHint: string
  isLoading: boolean
  isStreaming: boolean
  isSubmitting: boolean
  isStopping: boolean
  isCompacting: boolean
  pendingSubmission: PendingSubmission | null
  pendingMemoryCount: number
  surfaces: PersistentSurfaceItem[]
  moreSurfaces: boolean
  artifactDrawer: ArtifactDrawerState
  previewImageUrl: string
}

const THINKING_LEVELS = new Set(['off', 'medium', 'high', 'ultra'])
const SAFE_ID = /^[A-Za-z0-9_-]{1,128}$/
const UNCONFIRMED_KEY = 'chat-turn-unconfirmed'
const SESSION_KEY = 'chat-session'
const TOKEN_KEY = 'chat-token'

interface StoredComposerPrefs {
  version: 2
  current_model: string
  levels: Record<string, string>
}

function readSessionStorage(key: string): string {
  try {
    return sessionStorage.getItem(key) || ''
  } catch {
    return ''
  }
}

function writeSessionStorage(key: string, value: string): void {
  try {
    sessionStorage.setItem(key, value)
  } catch {
    // Ignore restricted storage
  }
}

function removeSessionStorage(key: string): void {
  try {
    sessionStorage.removeItem(key)
  } catch {
    // Ignore restricted storage
  }
}

function readLocalStorage(key: string): string {
  try {
    return localStorage.getItem(key) || ''
  } catch {
    return ''
  }
}

function writeLocalStorage(key: string, value: string): void {
  try {
    localStorage.setItem(key, value)
  } catch {
    // Ignore restricted storage
  }
}

async function prepareImageBlob(file: File): Promise<Blob> {
  if (!file.size || file.size > 12 * 1024 * 1024) {
    throw new Error('原图不能超过 12 MiB，请先缩小图片。')
  }
  const data = new Uint8Array(await file.slice(0, 262144).arrayBuffer())
  const view = new DataView(data.buffer)
  let width = 0
  let height = 0
  let mimeType = ''
  if (
    data.length >= 24 &&
    data[0] === 137 &&
    data[1] === 80 &&
    data[2] === 78 &&
    data[3] === 71 &&
    view.getUint32(4) === 0x0d0a1a0a
  ) {
    width = view.getUint32(16)
    height = view.getUint32(20)
    mimeType = 'image/png'
  } else if (data[0] === 255 && data[1] === 216) {
    let offset = 2
    while (offset + 4 <= data.length) {
      if (data[offset++] !== 255) break
      while (data[offset] === 255) offset++
      const marker = data[offset++]
      if (marker === undefined || marker === 217 || marker === 218) break
      if (marker === 1 || (marker >= 208 && marker <= 215)) continue
      if (offset + 2 > data.length) break
      const len = view.getUint16(offset)
      if (len < 2 || offset + len > data.length) break
      if ([192, 193, 194, 195, 197, 198, 199, 201, 202, 203, 205, 206, 207].includes(marker) && len >= 7) {
        height = view.getUint16(offset + 3)
        width = view.getUint16(offset + 5)
        mimeType = 'image/jpeg'
        break
      }
      offset += len
    }
  }
  if (!mimeType || !width || !height) {
    throw new Error('请选择有效的 JPEG 或 PNG 图片。')
  }
  if (width * height > 40_000_000) {
    throw new Error('图片尺寸过大，请先缩小后再添加。')
  }
  const ratio = Math.min(1, 1600 / Math.max(width, height))
  const tw = Math.max(1, Math.round(width * ratio))
  const th = Math.max(1, Math.round(height * ratio))
  let source: ImageBitmap | HTMLImageElement | null = null
  let tempUrl = ''
  try {
    if (typeof createImageBitmap === 'function') {
      source = await createImageBitmap(file, {
        imageOrientation: 'from-image',
        resizeWidth: tw,
        resizeHeight: th,
        resizeQuality: 'high',
      })
    } else {
      tempUrl = URL.createObjectURL(file)
      const img = new Image()
      img.src = tempUrl
      await img.decode()
      source = img
    }
    const canvas = document.createElement('canvas')
    const sw = source instanceof HTMLImageElement ? source.naturalWidth : source.width
    const sh = source instanceof HTMLImageElement ? source.naturalHeight : source.height
    const scale = Math.min(1, 1600 / Math.max(sw, sh))
    canvas.width = Math.max(1, Math.round(sw * scale))
    canvas.height = Math.max(1, Math.round(sh * scale))
    const ctx = canvas.getContext('2d')
    if (!ctx) throw new Error('当前浏览器无法处理图片。')
    ctx.drawImage(source, 0, 0, canvas.width, canvas.height)
    const blob = await new Promise<Blob | null>(resolve => canvas.toBlob(resolve, mimeType, 0.85))
    canvas.width = canvas.height = 1
    if (!blob || blob.size > 4 * 1024 * 1024) {
      throw new Error('处理后的图片超过 4 MiB，请缩小后再试。')
    }
    return blob
  } finally {
    if (source && 'close' in source) source.close()
    if (tempUrl) URL.revokeObjectURL(tempUrl)
  }
}

async function saveNativeSession(token: string) {
  if (typeof navigator === 'undefined' || !/ChatAgentAndroid\//.test(navigator.userAgent) || !token.startsWith('dvc1_')) return
  const bridge = (window as Window & { ChatAndroidAuth?: { save: (token: string) => Promise<void> } }).ChatAndroidAuth
  await bridge?.save(token).catch(() => {})
}

// The one mapping from a tool name to the operation kind the drawer shows. The service
// exposes local jobs as local_job; local_job_status is only its read alias, so every
// entry point (tool row, waiting bar, workspace list) has to open the same detail.
export function operationKind(toolName: string): 'workspace_shell' | 'web_script' | 'local_job' | '' {
  switch (toolName) {
    case 'workspace_shell':
    case 'workspace_env':
      return 'workspace_shell'
    case 'web_script':
      return 'web_script'
    case 'local_job':
    case 'local_job_start':
    case 'local_job_status':
      return 'local_job'
    default:
      return ''
  }
}

export class ChatStore {
  private listeners = new Set<() => void>()
  private token = ''
  private authKind: 'owner' | 'device' | '' = ''
  private config: ServerConfig | null = null
  private transport: TransportState
  private offline = typeof navigator !== 'undefined' ? !navigator.onLine : false
  private noticeText = ''
  private sessions: SessionInfo[] = []
  private currentSessionId: string | null = null
  private sessionFilter = ''
  private roles: RoleInfo[] = []
  private roleID = 'companion'
  private history: SessionHistoryPayload | null = null
  private contracts = new Map<string, { artifacts: ArtifactItem[] }>()
  private modelOptions: { default_model: string; default_thinking: string; models: ModelOption[] } | null = null
  private selectedModel = ''
  private selectedThinking = 'off'
  private prefsScope = ''
  private prefs: StoredComposerPrefs = { version: 2, current_model: '', levels: {} }
  private hostTools: HostToolsState | null = null
  private draftText = ''
  private readonly sessionDrafts = new Map<string, string>()
  // Open editors (results, role documents, memory notes) register while they
  // hold uncommitted changes. The text itself stays in the page's memory; this
  // only tells the shell update guard that a reload would drop someone's work.
  private readonly editTransactions = new Map<number, string>()
  private nextEditID = 1

  private readonly parkedImages = new Map<string, ImageDraft[]>()
  private surfaceRequest = 0
  private contractRequest = 0

  private clearParkedDrafts(): void {
    this.sessionDrafts.clear()
    for (const drafts of this.parkedImages.values()) drafts.forEach(d => URL.revokeObjectURL(d.url))
    this.parkedImages.clear()
    this.clearImageDrafts(false)
  }

  private switchDraft(next: string): void {
    const current = this.currentSessionId
    if (current === next) return
    if (current) {
      if (this.history?.id === current) {
        const active = this.history.active
        this.sessions = this.sessions.map(item => item.id === current ? { ...item, active } : item)
      }
      if (this.draftImages.length) this.parkedImages.set(current, this.draftImages)
      if (this.draftText) this.sessionDrafts.set(current, this.draftText)
      else this.sessionDrafts.delete(current)
    }
    this.draftImages = this.parkedImages.get(next) || []
    this.parkedImages.delete(next)
    this.draftText = this.sessionDrafts.get(next) ?? ''
    this.sessionDrafts.delete(next)
  }
  private draftImages: ImageDraft[] = []
  private imageBusy = false
  private isLoading = false
  private isSubmitting = false
  private isStopping = false
  private isCompacting = false
  private pendingSubmission: PendingSubmission | null = null
  private pendingMemoryCount = 0
  private surfaces: PersistentSurfaceItem[] = []
  private surfaceCursor = ''
  // Reconcile the loaded page range, including removals on another device.
  private surfacePages = 1
  private liveOverlay: LiveStreamOverlay | null = null
  private approvalStates = new Map<string, ApprovalRecordState>()
  private imageBlobCache = new Map<string, Promise<string>>()
  private artifactDrawer: ArtifactDrawerState = { open: false, title: '' }
  private artifactObjectUrl = ''
  private previewImageUrl = ''
  private pollTimer: ReturnType<typeof setTimeout> | null = null
  private pollAbort: AbortController | null = null
  private authEpoch = 0
  private sessionListRequest = 0
  private sessionEpoch = 0
  private pollFailures = 0
  private renewHandler: (() => Promise<string>) | null = null
  private deviceRenewal: Promise<string> | null = null
  private onUnauthorizedHandler: (() => void) | null = null
  private cachedSnapshot: ChatSnapshot | null = null

  readonly client: SSEClient

  constructor() {
    const nativeShell = typeof navigator !== 'undefined' && /ChatAgentAndroid\//.test(navigator.userAgent)
    this.transport = createTransportState(nativeShell ? 'securewire' : 'http')
    this.client = new SSEClient({
      getToken: () => this.token,
      getAuthEpoch: () => this.authEpoch,
      getTransport: () => this.transport,
      onTransportUpdate: resync => {
        if (resync && this.token) {
          this.transport.resync = false
          void this.refreshAllAfterResync()
        } else {
          this.emit()
        }
      },
      onRenewToken: async () => {
        const renew = this.renewHandler
        if (this.authKind !== 'device') throw new ApiError('请重新登录', 401, 'owner_login_required')
        if (!renew) throw new Error('设备续签未就绪')
        if (this.deviceRenewal) return this.deviceRenewal
        const epoch = this.authEpoch
        const pending = (async () => {
          const next = await renew()
          if (epoch !== this.authEpoch) throw new Error('登录状态已变化')
          this.token = next
          await saveNativeSession(next)
          return next
        })()
        this.deviceRenewal = pending
        try {
          return await pending
        } finally {
          if (this.deviceRenewal === pending) this.deviceRenewal = null
        }
      },
      onUnauthorized: () => {
        this.logout(false)
        this.onUnauthorizedHandler?.()
      },
    })
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener)
    return () => {
      this.listeners.delete(listener)
    }
  }

  private emit(): void {
    this.cachedSnapshot = null
    for (const listener of this.listeners) {
      listener()
    }
  }

  getSnapshot = (): ChatSnapshot => {
    if (this.cachedSnapshot) return this.cachedSnapshot
    const isStreaming = Boolean(this.history?.active || this.liveOverlay)
    this.cachedSnapshot = {
      token: this.token,
      authKind: this.authKind,
      authenticated: Boolean(this.token && this.config),
      config: this.config,
      transport: { ...this.transport },
      offline: this.offline,
      notice: this.noticeText,
      sessions: this.sessions,
      currentSessionId: this.currentSessionId,
      sessionFilter: this.sessionFilter,
      roles: this.roles,
      roleID: this.roleID,
      history: this.history,
      turns: this.cachedTurnModels(),
      modelState: {
        models: this.modelOptions?.models || [],
        model: this.selectedModel,
        thinking: this.selectedThinking,
      },
      hostTools: this.hostTools,
      draftText: this.draftText,
      draftImages: this.draftImages,
      imageBusy: this.imageBusy,
      imageHint: this.imageBusy
        ? '正在处理/上传图片…'
        : this.draftImages.length
          ? `${this.draftImages.length}/3 张图片 · 点击发送后上传并交给所选模型理解`
          : '',
      isLoading: this.isLoading,
      isStreaming,
      isSubmitting: this.isSubmitting,
      isStopping: this.isStopping,
      isCompacting: this.isCompacting,
      pendingSubmission: this.pendingSubmission,
      pendingMemoryCount: this.pendingMemoryCount,
      surfaces: this.surfaces,
      moreSurfaces: !!this.surfaceCursor,
      artifactDrawer: this.artifactDrawer,
      previewImageUrl: this.previewImageUrl,
    }
    return this.cachedSnapshot
  }

  // True when reloading would throw away something the user has not sent yet: a draft
  // in any session, parked images, an upload in flight or a submission awaiting its
  // receipt. A shell update must prompt instead of reloading over it.
  hasUnsavedWork(): boolean {
    if (this.draftText.trim() || this.draftImages.length) return true
    for (const text of this.sessionDrafts.values()) if (text.trim()) return true
    for (const drafts of this.parkedImages.values()) if (drafts.length) return true
    if (this.editTransactions.size) return true
    return Boolean(this.pendingSubmission || this.imageBusy || this.isSubmitting)
  }

  beginEdit(label = ''): number {
    const id = this.nextEditID++
    this.editTransactions.set(id, label)
    this.emit()
    return id
  }

  endEdit(id: number): void {
    if (this.editTransactions.delete(id)) this.emit()
  }

  hasPendingEdits(): boolean {
    return this.editTransactions.size > 0
  }

  setDeviceAuthHooks(hooks: { renew: () => Promise<string>; onUnauthorized: () => void }): void {
    this.renewHandler = hooks.renew
    this.onUnauthorizedHandler = hooks.onUnauthorized
  }

  setOffline(offline: boolean): void {
    this.offline = offline
    if (offline) this.transport.phase = 'offline'
    else if (this.transport.phase === 'offline') this.transport.phase = 'reconnecting'
    this.emit()
    if (!offline && this.token && this.currentSessionId) {
      void this.refreshHistory()
    }
  }

  setNotice(text = ''): void {
    this.noticeText = text
    this.emit()
  }

  setSessionFilter(value: string): void {
    this.sessionFilter = value
    this.emit()
  }

  setDraftText(value: string): void {
    this.draftText = value
    this.emit()
  }

  setPreviewImageUrl(url: string): void {
    this.previewImageUrl = url
    this.emit()
  }

  private cancelPoll(): void {
    if (this.pollTimer) {
      clearTimeout(this.pollTimer)
      this.pollTimer = null
    }
    this.pollAbort?.abort()
    this.pollAbort = null
  }

  private schedulePoll(): void {
    if (this.pollTimer) {
      clearTimeout(this.pollTimer)
      this.pollTimer = null
    }
    if (!this.token || !this.currentSessionId || this.offline) return
    if (typeof document !== 'undefined' && document.visibilityState !== 'visible') return
    const waiting =
      Boolean(this.history?.active) ||
      (!this.history?.queue_paused && Boolean(this.history?.turns?.some(t => t.status === 'queued'))) ||
      this.pendingSubmission?.phase === 'uncertain'
    const sharedChannel = this.history?.channel?.conversation_kind === 'private'
    if (waiting || sharedChannel) {
      const interval = waiting ? (this.pendingSubmission && !this.history?.active ? 1500 : 600) : 4500
      const delay = this.pollFailures ? Math.max(interval, Math.min(5000, 1000 * this.pollFailures)) : interval
      this.pollTimer = setTimeout(() => {
        void this.refreshHistory()
      }, delay)
    }
  }

  async connect(token: string, authKind: 'owner' | 'device' = 'owner'): Promise<void> {
    const epoch = ++this.authEpoch
    this.deviceRenewal = null
    const connection = new SSEClient({ getToken: () => token, getTransport: () => this.transport })
    const status = await connection.json<ServerConfig>('/api/status')
    if (epoch !== this.authEpoch) return
    this.cancelPoll()
    if (this.token && this.token !== token) {
      this.draftText = ''
      this.clearParkedDrafts()
    }
    this.token = token
    this.authKind = authKind
    this.config = status
    this.noticeText = ''

    try {
      if (adoptTransportInfo(this.transport, status.transport)) {
        this.transport.resync = false
      }
      removeSessionStorage(TOKEN_KEY)
      if (authKind === 'device') {
        setDeviceLoginPaused(false)
        await saveNativeSession(token)
      }
      if (epoch !== this.authEpoch) return

      await Promise.all([this.refreshOptions(), this.loadRoles(), this.refreshSessions(), this.refreshMemoryCount()])
      if (epoch !== this.authEpoch) return
      void this.refreshHostTools()

      const remembered = readSessionStorage(SESSION_KEY)
      const selected =
        this.sessions.find(item => item.id === remembered && !item.unavailable) ||
        this.sessions.find(item => !item.unavailable)
      if (selected) {
        await this.selectSession(selected.id)
      }
      if (status.demo) {
        this.setNotice('当前为本地演示模式，回复用于体验界面，没有调用真实模型。')
      }
      this.emit()
    } catch (error) {
      if (epoch !== this.authEpoch) return
      this.token = ''
      this.config = null
      this.authKind = ''
      this.emit()
      throw error
    }
  }

  logout(explicit = true): void {
    const token = this.token
    this.authEpoch++
    this.deviceRenewal = null
    this.sessionEpoch++
    this.cancelPoll()
    this.token = ''
    this.authKind = ''
    this.config = null
    this.sessions = []
    this.currentSessionId = null
    this.history = null
    this.surfaces = []
    this.surfaceCursor = ''
    this.surfacePages = 1
    this.liveOverlay = null
    this.contracts.clear()
    this.approvalStates.clear()
    this.hostTools = null
    this.pendingSubmission = null
    this.draftText = ''
    this.clearParkedDrafts()
    this.clearImageBlobCache()
    this.previewImageUrl = ''
    this.closeArtifactDrawer()
    removeSessionStorage(TOKEN_KEY)
    if (explicit) {
      removeSessionStorage(SESSION_KEY)
      removeSessionStorage(UNCONFIRMED_KEY)
    }
    const nativeShell = typeof navigator !== 'undefined' && /ChatAgentAndroid\//.test(navigator.userAgent)
    if (explicit) setDeviceLoginPaused(true)
    if (explicit && token.startsWith('dvc1_')) {
      void fetch('/api/device/logout', {
        method: 'POST', headers: { Authorization: `Bearer ${token}` }, keepalive: true, cache: 'no-store',
      }).catch(() => {})
    }
    if (explicit && nativeShell) {
      const win = window as unknown as { ChatAndroidAuth?: { forget: () => Promise<void> } }
      void win.ChatAndroidAuth?.forget().catch(() => {})
    }
    this.emit()
  }

  private async refreshAllAfterResync(): Promise<void> {
    await Promise.allSettled([
      this.refreshSessions(),
      this.refreshHistory(),
      this.refreshMemoryCount(),
      ...(this.currentSessionId ? [this.refreshSurfaces(this.currentSessionId)] : []),
    ])
    this.emit()
  }

  async refreshSurfaces(sessionId = this.currentSessionId, earlier = false): Promise<void> {
    if (sessionId !== this.currentSessionId || (earlier && !this.surfaceCursor)) return
    const request = ++this.surfaceRequest
    if (!sessionId || !this.token) {
      this.surfaces = []
      this.surfaceCursor = ''
      this.surfacePages = 1
      this.emit()
      return
    }
    try {
      const base = `/api/sessions/${encodeURIComponent(sessionId)}/surfaces`
      let cursor = earlier ? this.surfaceCursor : ''
      let pages = earlier ? this.surfacePages : 0
      const until = this.surfacePages + (earlier ? 1 : 0)
      const items = new Map<string, PersistentSurfaceItem>()
      do {
        const res = await this.client.json<{ items?: PersistentSurfaceItem[]; next?: string }>(
          base + (cursor ? '?before=' + encodeURIComponent(cursor) : ''),
        )
        if (request !== this.surfaceRequest || sessionId !== this.currentSessionId) return
        if (!Array.isArray(res?.items) && res?.items != null) return
        for (const item of res?.items || []) {
          if ((items.get(item.id)?.revision ?? 0) <= item.revision) items.set(item.id, item)
        }
        pages++
        if (cursor && cursor === res.next) return
        cursor = res.next || ''
      } while (cursor && pages < until)
      if (earlier) for (const item of this.surfaces) {
        if (!items.has(item.id)) items.set(item.id, item)
      }
      this.surfaces = [...items.values()]
      this.surfaceCursor = cursor
      this.surfacePages = pages
      this.emit()
    } catch {
      // Non-fatal: keep last confirmed surfaces while connection recovers
    }
  }

  // A declarative card interaction: validate the revision on the server, then
  // either acknowledge it or (when trigger_turn is set) enqueue the next turn.
  // A stale revision reloads the surfaces so the click acts on the latest view.
  async submitSurfaceAction(
    surfaceId: string,
    revision: number,
    action: string,
    payload: unknown,
    triggerTurn: boolean,
  ): Promise<boolean> {
    const sid = this.currentSessionId
    const epoch = this.authEpoch
    if (!sid || !this.token) return false
    try {
      const result = await this.client.json<{ accepted?: boolean }>(
        `/api/sessions/${encodeURIComponent(sid)}/surfaces/${encodeURIComponent(surfaceId)}/action`,
        {
          method: 'POST',
          body: JSON.stringify({ surface_id: surfaceId, revision, action, payload, trigger_turn: triggerTurn }),
        },
      )
      if (sid !== this.currentSessionId || epoch !== this.authEpoch) return false
      if (result?.accepted && triggerTurn) this.setNotice('已根据你的操作继续推演。')
      return Boolean(result?.accepted)
    } catch (error) {
      if (sid !== this.currentSessionId || epoch !== this.authEpoch) return false
      if ((error as { status?: number }).status === 409) {
        await this.refreshSurfaces(sid)
        this.setNotice('卡片已更新，请按最新版本重试。')
        return false
      }
      this.setNotice((error as Error).message || '卡片操作未提交成功，请稍后重试。')
      return false
    }
  }

  async deleteSurface(surfaceId: string, revision: number): Promise<void> {
    const sid = this.currentSessionId
    const epoch = this.authEpoch
    if (!sid || !this.token) return
    try {
      await this.client.json(
        `/api/sessions/${encodeURIComponent(sid)}/surfaces/${encodeURIComponent(surfaceId)}?revision=${encodeURIComponent(String(revision))}`,
        { method: 'DELETE' },
      )
      if (sid !== this.currentSessionId || epoch !== this.authEpoch) return
      // Invalidate older list requests before publishing the confirmed removal.
      // A failed follow-up refresh must not leave a deleted action clickable.
      this.surfaceRequest++
      this.surfaces = this.surfaces.filter(item => item.id !== surfaceId || item.revision > revision)
      this.emit()
      await this.refreshSurfaces(sid)
    } catch (error) {
      if (sid !== this.currentSessionId || epoch !== this.authEpoch) return
      this.setNotice((error as Error).message || '移除持久化界面失败。')
      if (sid === this.currentSessionId) await this.refreshSurfaces(sid)
    }
  }

  async loadRoles(): Promise<void> {
    const roles = await this.client.json<RoleInfo[]>('/api/roles')
    this.roles = Array.isArray(roles) ? roles.filter(r => r.id === 'companion') : []
    this.emit()
  }

  async refreshSessions(): Promise<void> {
    if (!this.token) return
    const epoch = this.authEpoch
    const sequence = ++this.sessionListRequest
    const before = this.sessions
    const sessions = await this.client.json<SessionInfo[]>('/api/sessions')
    if (epoch !== this.authEpoch || sequence !== this.sessionListRequest || before !== this.sessions) return
    this.sessions = sessions
    this.emit()
  }

  async refreshMemoryCount(): Promise<void> {
    if (!this.token) return
    try {
      const entries = await this.client.json<Array<{ status: string }>>(
        `/api/memory?role_id=${encodeURIComponent(this.roleID)}`,
      )
      this.pendingMemoryCount = Array.isArray(entries) ? entries.filter(e => e.status === 'pending').length : 0
      this.emit()
    } catch {
      // Non-fatal
    }
  }

  async refreshHostTools(): Promise<void> {
    if (!this.token || !this.config?.device_admin) {
      this.hostTools = null
      this.emit()
      return
    }
    try {
      this.hostTools = await this.client.json<HostToolsState>('/api/host-tools')
    } catch {
      this.hostTools = null
    }
    this.emit()
  }

  async toggleHostTools(): Promise<void> {
    if (!this.currentSessionId || !this.hostTools || !this.config?.device_admin) return
    const granted =
      this.hostTools.sessions.includes(this.currentSessionId) ||
      this.hostTools.env_sessions.includes(this.currentSessionId)
    if (this.hostTools.env_sessions.includes(this.currentSessionId)) {
      this.setNotice('该会话的主机运维访问由部署环境变量授予，无法在界面关闭。')
      return
    }
    const want = !granted
    try {
      this.hostTools = await this.client.json<HostToolsState>('/api/host-tools/sessions', {
        method: 'POST',
        body: JSON.stringify({ session: this.currentSessionId, allow: want }),
      })
      this.setNotice(want ? '已为当前会话开启主机/运维工具。' : '已关闭当前会话的主机/运维工具。')
    } catch (error) {
      this.setNotice((error as Error).message || '更新运维访问失败。')
    }
    this.emit()
  }

  async refreshOptions(): Promise<void> {
    if (!this.token) return
    const raw = await this.client.json<{
      default_model: string
      default_thinking: string
      models: ModelOption[]
    }>('/api/chat/options')
    const models = (raw.models || []).filter(
      m => typeof m.id === 'string' && Array.isArray(m.thinking) && m.thinking.some(l => THINKING_LEVELS.has(l)),
    )
    this.modelOptions = {
      default_model: raw.default_model,
      default_thinking: raw.default_thinking || 'off',
      models,
    }
    this.loadComposerPrefs()
    this.resolveModelSelection()
    this.emit()
  }

  private loadComposerPrefs(): void {
    const method = this.config?.auth_method || this.authKind
    const scope =
      method === 'owner'
        ? 'owner'
        : method === 'device' && this.config?.device_id
          ? `device:${this.config.device_id}`
          : ''
    this.prefsScope = scope
    if (!scope) return
    const key = `chat-agent-composer:v2:${JSON.stringify([typeof location !== 'undefined' ? location.origin : '', scope])}`
    try {
      const parsed = JSON.parse(readLocalStorage(key) || 'null') as StoredComposerPrefs | null
      if (parsed && parsed.version === 2 && typeof parsed.levels === 'object') {
        this.prefs = parsed
        return
      }
    } catch {
      // Ignore malformed stored preference
    }
    this.prefs = { version: 2, current_model: '', levels: {} }
  }

  private persistComposerPrefs(): void {
    if (!this.prefsScope) return
    const key = `chat-agent-composer:v2:${JSON.stringify([typeof location !== 'undefined' ? location.origin : '', this.prefsScope])}`
    writeLocalStorage(key, JSON.stringify(this.prefs))
    const win = window as unknown as { ChatAndroidPreferences?: { save: (s: string, v: StoredComposerPrefs) => Promise<void> } }
    void win.ChatAndroidPreferences?.save(this.prefsScope, this.prefs).catch(() => {})
  }

  private resolveModelSelection(overrideModel?: string, overrideThinking?: string): void {
    if (!this.modelOptions) return
    const models = this.modelOptions.models
    const wanted = overrideModel || this.prefs.current_model || this.modelOptions.default_model
    const chosen = models.find(m => m.id === wanted) || models.find(m => m.id === this.modelOptions?.default_model) || models[0]
    if (!chosen) return
    const available = chosen.thinking.filter(l => THINKING_LEVELS.has(l))
    const fallbackLevel = available.includes(this.modelOptions.default_thinking)
      ? this.modelOptions.default_thinking
      : available.includes('off')
        ? 'off'
        : available[0] || 'off'
    const req = overrideThinking || this.prefs.levels[chosen.id] || fallbackLevel
    this.selectedModel = chosen.id
    this.selectedThinking = available.includes(req) ? req : fallbackLevel
  }

  selectModelThinking(model: string, thinking: string): void {
    if (!this.modelOptions) return
    const target = this.modelOptions.models.find(m => m.id === model)
    if (!target) return
    const available = target.thinking.filter(l => THINKING_LEVELS.has(l))
    const level = available.includes(thinking) ? thinking : available.includes('off') ? 'off' : available[0] || 'off'
    this.selectedModel = target.id
    this.selectedThinking = level
    this.prefs = {
      version: 2,
      current_model: target.id,
      levels: { ...this.prefs.levels, [target.id]: level },
    }
    this.persistComposerPrefs()
    this.emit()
  }

  async createSession(): Promise<SessionInfo> {
    const epoch = this.authEpoch
    const item = await this.client.json<SessionInfo>('/api/sessions', {
      method: 'POST',
      body: JSON.stringify({ role_id: 'companion' }),
    })
    if (epoch !== this.authEpoch) throw new Error('登录状态已变化')
    if (this.currentSessionId) this.switchDraft(item.id)
    this.roleID = item.role_id || 'companion'
    this.currentSessionId = item.id
    writeSessionStorage(SESSION_KEY, item.id)
    this.sessions = [item, ...this.sessions.filter(s => s.id !== item.id)]
    this.history = {
      id: item.id,
      messages: [],
      active: false,
      role_id: this.roleID,
      turns: [],
      queue_paused: false,
    }
    this.emit()
    return item
  }

  async newChat(): Promise<void> {
    if (this.isLoading || this.isSubmitting || this.isCompacting || this.imageBusy) return
    this.cancelPoll()
    this.sessionEpoch++
    this.isLoading = true
    this.noticeText = ''
    this.emit()
    let failed = false
    try {
      await this.createSession()
      this.resetSessionPreviews()
      this.pendingSubmission = null
      this.schedulePoll()
    } catch (error) {
      failed = true
      this.setNotice((error as Error).message || '创建新会话失败。')
    } finally {
      this.isLoading = false
      // Same reason as selectSession: the previous conversation is still on screen
      // and must keep refreshing after the switch fails.
      if (failed) this.schedulePoll()
      this.emit()
    }
  }

  async selectSession(id: string): Promise<void> {
    if (this.isSubmitting || this.isCompacting || this.imageBusy) return
    const epoch = ++this.sessionEpoch
    this.cancelPoll()
    this.isLoading = true
    this.noticeText = ''
    this.emit()
    let failed = false
    try {
      const history = await this.client.json<SessionHistoryPayload>(`/api/sessions/${encodeURIComponent(id)}/messages`)
      if (epoch !== this.sessionEpoch || !this.token) return
      if (id !== this.currentSessionId) {
        this.switchDraft(id)
        this.resetSessionPreviews()
      }
      this.currentSessionId = id
      this.roleID = history.role_id || 'companion'
      writeSessionStorage(SESSION_KEY, id)
      this.pendingSubmission = this.restorePendingSubmission(id)
      this.applyHistory(history)
      void this.syncContracts(id)
      void this.refreshSurfaces(id)
      void this.refreshHostTools()
      this.schedulePoll()
    } catch (error) {
      failed = true
      if (epoch === this.sessionEpoch) {
        this.setNotice((error as Error).message || '读取会话失败。')
      }
    } finally {
      if (epoch === this.sessionEpoch) {
        this.isLoading = false
        // The poller was stopped before the request. Staying on the previous
        // conversation with nothing polling it would leave the screen looking live
        // while it silently stopped updating.
        if (failed) this.schedulePoll()
        this.emit()
      }
    }
  }

  async deleteSession(item: SessionInfo): Promise<void> {
    try {
      await this.client.json(`/api/sessions/${encodeURIComponent(item.id)}`, { method: 'DELETE' })
      this.sessions = this.sessions.filter(s => s.id !== item.id)
      this.sessionDrafts.delete(item.id)
      this.parkedImages.get(item.id)?.forEach(d => URL.revokeObjectURL(d.url))
      this.parkedImages.delete(item.id)
      if (this.currentSessionId === item.id) {
        this.draftText = ''
        this.clearImageDrafts(false)
        this.savePendingSubmission(null)
        this.resetSessionPreviews()
        this.cancelPoll()
        this.currentSessionId = null
        this.history = null
        this.surfaces = []
        this.surfaceCursor = ''
        this.surfacePages = 1
        removeSessionStorage(SESSION_KEY)
        const next = this.sessions.find(s => !s.unavailable)
        if (next) await this.selectSession(next.id)
      }
      this.emit()
    } catch (error) {
      this.setNotice((error as Error).message || '删除会话失败。')
    }
  }

  async resetCurrentSession(): Promise<void> {
    if (!this.currentSessionId) return
    try {
      await this.client.json(`/api/sessions/${encodeURIComponent(this.currentSessionId)}/reset`, {
        method: 'POST',
      })
      await this.refreshSessions()
      await this.selectSession(this.currentSessionId)
    } catch (error) {
      this.setNotice((error as Error).message || '重置失败。')
    }
  }

  async compactCurrentSession(): Promise<{ changed: boolean; summary?: { content: string } }> {
    if (!this.currentSessionId || this.isCompacting || this.history?.active) {
      throw new Error('当前无法整理上下文')
    }
    this.isCompacting = true
    this.emit()
    try {
      const result = await this.client.json<{ changed: boolean; summary?: { content: string } }>(
        `/api/sessions/${encodeURIComponent(this.currentSessionId)}/compact`,
        { method: 'POST' },
      )
      if (this.history && result.summary) {
        this.history = { ...this.history, summary: result.summary }
      }
      return result
    } finally {
      this.isCompacting = false
      this.emit()
    }
  }

  async refreshHistory(): Promise<void> {
    const sid = this.currentSessionId
    if (!sid || !this.token || this.offline) return
    if (this.pollAbort) this.pollAbort.abort()
    const controller = new AbortController()
    this.pollAbort = controller
    const epoch = this.sessionEpoch
    try {
      const prefix = this.history?.id === sid ? this.history.messages ?? [] : []
      const after = prefix.at(-1)?.id
      const cursor = after && this.history?.generation === this.transport.generation
        ? `?count=${prefix.length}&after=${encodeURIComponent(after)}` : ''
      const value = await this.client.json<SessionHistoryPayload>(
        `/api/sessions/${encodeURIComponent(sid)}/messages${cursor}`,
        { signal: controller.signal },
      )
      if (controller.signal.aborted || epoch !== this.sessionEpoch || sid !== this.currentSessionId) return
      if (value.message_offset) {
        if (!cursor || value.message_offset !== prefix.length || value.generation !== this.transport.generation) {
          this.transport.generation = ''
          throw new Error('会话历史已变化，正在重新同步。')
        }
        value.messages = value.messages?.length ? prefix.concat(value.messages) : prefix
      } else {
        value.messages ??= []
      }
      this.pollFailures = 0
      const previous = this.history
      const prevActive = Boolean(previous?.active)
      const previousTurn = previous?.turns.at(-1)
      const nextTurn = value.turns.at(-1)
      const toolStates = (turn?: TurnRecord) => turn?.tools?.map(tool => `${tool.id}:${tool.status}`).join(',') || ''
      const relatedChanged = previous?.messages.length !== value.messages.length ||
        prevActive !== Boolean(value.active) || previousTurn?.id !== nextTurn?.id ||
        previousTurn?.status !== nextTurn?.status || toolStates(previousTurn) !== toolStates(nextTurn)
      this.applyHistory(value)
      if (relatedChanged) {
        void this.syncContracts(sid)
        void this.refreshSurfaces(sid)
      }
      const pending = this.pendingSubmission
      if (pending?.phase === 'uncertain') {
        try {
          const receipt = await this.client.json<{ id: string }>(`/api/sessions/${encodeURIComponent(sid)}/turns/${encodeURIComponent(pending.request_id)}`, { signal: controller.signal })
          if (receipt.id === pending.request_id && epoch === this.sessionEpoch && this.pendingSubmission === pending) {
            this.savePendingSubmission(null)
            if (!pending.preserveDraft) this.clearSubmittedImages(pending.image_ids)
            this.setNotice('已确认上一条消息送达。')
          }
        } catch {
          // Keep the original request ID until it is found or the user retries.
        }
      }
      if (prevActive && !value.active) {
        void Promise.allSettled([this.refreshSessions(), this.refreshMemoryCount()])
      }
    } catch (error) {
      if ((error as Error)?.name !== 'AbortError' && epoch === this.sessionEpoch) {
        this.pollFailures += 1
      }
    } finally {
      if (this.pollAbort === controller) {
        this.pollAbort = null
        this.schedulePoll()
      }
    }
  }

  private applyHistory(value: SessionHistoryPayload): void {
    const turns = Array.isArray(value.turns) ? value.turns : []
    this.history = { ...value, turns }
    this.roleID = value.role_id || 'companion'
    if (this.pendingSubmission) {
      const pending = this.pendingSubmission
      const matched = turns.some(
        item =>
          item.id === pending.request_id &&
          (!!pending.regenerate_from || item.content === pending.content) &&
          item.mode === pending.mode,
      )
      if (matched) {
        this.savePendingSubmission(null)
        if (!pending.preserveDraft) this.clearSubmittedImages(pending.image_ids)
        this.noticeText = ''
      }
    }
    this.emit()
  }

  private async syncContracts(sid: string): Promise<void> {
    const request = ++this.contractRequest
    try {
      const tasks = await this.client.json<Array<{ id: string; runs?: Array<{ operations?: Array<{ artifacts?: ArtifactItem[] }> }> }>>(
        `/api/sessions/${encodeURIComponent(sid)}/tasks`,
      )
      if (request !== this.contractRequest || sid !== this.currentSessionId) return
      const next = new Map<string, { artifacts: ArtifactItem[] }>()
      for (const task of Array.isArray(tasks) ? tasks : []) {
        const artifacts: ArtifactItem[] = []
        for (const run of task.runs || []) {
          for (const op of run.operations || []) {
            for (const artifact of op.artifacts || []) {
              if (artifact.download) artifacts.push(artifact)
            }
          }
        }
        if (artifacts.length) next.set(task.id, { artifacts })
      }
      this.contracts = next
      this.emit()
    } catch {
      // Non-fatal
    }
  }

  async addImageFiles(files: FileList): Promise<void> {
    const available = 3 - this.draftImages.length
    if (available <= 0) {
      this.setNotice('每条消息最多添加 3 张图片。')
      return
    }
    if (files.length > available) {
      this.setNotice('每条消息最多添加 3 张图片。')
    }
    this.imageBusy = true
    this.emit()
    try {
      for (const file of Array.from(files).slice(0, available)) {
        const blob = await prepareImageBlob(file)
        const url = URL.createObjectURL(blob)
        this.draftImages = [...this.draftImages, { id: url, blob, url }]
        this.emit()
      }
    } catch (error) {
      this.setNotice((error as Error).message || '图片读取失败，请重试。')
    } finally {
      this.imageBusy = false
      this.emit()
    }
  }

  removeImageDraft(id: string): void {
    const target = this.draftImages.find(d => d.id === id)
    if (!target) return
    URL.revokeObjectURL(target.url)
    if (target.remoteId && target.sessionId && this.token) {
      void this.client
        .json(`/api/sessions/${encodeURIComponent(target.sessionId)}/images/${encodeURIComponent(target.remoteId)}`, {
          method: 'DELETE',
        })
        .catch(() => {})
    }
    this.draftImages = this.draftImages.filter(d => d.id !== id)
    this.emit()
  }

  private clearImageDrafts(discardRemote: boolean): void {
    for (const draft of this.draftImages) {
      URL.revokeObjectURL(draft.url)
      if (discardRemote && draft.remoteId && draft.sessionId && this.token) {
        void this.client
          .json(`/api/sessions/${encodeURIComponent(draft.sessionId)}/images/${encodeURIComponent(draft.remoteId)}`, {
            method: 'DELETE',
          })
          .catch(() => {})
      }
    }
    this.draftImages = []
  }

  // A receipt confirms the message that was sent, not the draft as it stands when the
  // confirmation arrives. Someone who adds an image while the previous send is still
  // being confirmed keeps it, because it was never part of that submission.
  private clearSubmittedImages(imageIDs: string[] | undefined): void {
    if (!imageIDs || imageIDs.length === 0) return
    const submitted = new Set(imageIDs)
    const kept: ImageDraft[] = []
    for (const draft of this.draftImages) {
      if (draft.remoteId && submitted.has(draft.remoteId)) {
        URL.revokeObjectURL(draft.url)
        continue
      }
      kept.push(draft)
    }
    this.draftImages = kept
  }

  private storedSubmissions(): PendingSubmission[] {
    try {
      const value = JSON.parse(readSessionStorage(UNCONFIRMED_KEY) || 'null')
      return (Array.isArray(value) ? value : [value]).filter(
        item => item && typeof item.session === 'string' && typeof item.request_id === 'string' &&
          SAFE_ID.test(item.session) && SAFE_ID.test(item.request_id) && typeof item.content === 'string',
      )
    } catch {
      return []
    }
  }

  private restorePendingSubmission(sid: string): PendingSubmission | null {
    const item = this.storedSubmissions().find(entry => entry.session === sid)
    return item?.phase === 'submitting' ? { ...item, phase: 'uncertain' } : item || null
  }

  private savePendingSubmission(item: PendingSubmission | null): void {
    const sid = item?.session ?? this.pendingSubmission?.session ?? this.currentSessionId
    if (!sid) return
    const stored = this.storedSubmissions().filter(entry => entry.session !== sid)
    if (item) stored.push(item)
    this.pendingSubmission = item
    if (stored.length) writeSessionStorage(UNCONFIRMED_KEY, JSON.stringify(stored))
    else removeSessionStorage(UNCONFIRMED_KEY)
  }

  async regenerateTurn(root: string, anchor: string): Promise<boolean> {
    if (!root || !anchor || !this.currentSessionId || this.history?.active || this.history?.queue_paused) return false
    return this.sendTurn({ regenerate: { root, anchor } })
  }

  async sendTurn(options: { supplement?: boolean; contentOverride?: string; regenerate?: { root: string; anchor: string } } = {}): Promise<boolean> {
    const source = options.regenerate
    const useDraft = !source && options.contentOverride === undefined
    const draftAtSend = this.draftText
    const text = source ? '重新生成原回答' : (options.contentOverride ?? draftAtSend).trim()
    const isSupplement = Boolean(options.supplement)
    if ((!text && (!useDraft || !this.draftImages.length)) || this.imageBusy || !this.token || this.isLoading || this.isCompacting || this.isSubmitting) {
      return false
    }
    if (this.pendingSubmission) {
      this.setNotice('请先确认这段聊天中上一条消息的发送结果。')
      return false
    }
    if (isSupplement && (!this.history?.active || !text || (useDraft && this.draftImages.length))) {
      return false
    }
    if (new TextEncoder().encode(text).length > 65536) {
      this.setNotice('消息过长，请缩短到 64 KiB 以内。')
      return false
    }

    this.isSubmitting = true
    this.noticeText = ''
    this.emit()
    const epoch = this.authEpoch
    let submitted: PendingSubmission | undefined

    try {
      let sid = this.currentSessionId
      if (!sid) {
        const created = await this.createSession()
        sid = created.id
      }

      const imageIds: string[] = []
      if (useDraft && this.draftImages.length > 0) {
        const chosen = this.modelOptions?.models.find(m => m.id === this.selectedModel)
        if (!chosen?.vision) {
          throw new Error('当前所选模型不支持图片，请切换支持读图的模型或移除图片。')
        }
        this.imageBusy = true
        this.emit()
        try {
          for (const draft of this.draftImages) {
            if (!draft.remoteId) {
              const res = await this.client.json<{ id: string }>(
                `/api/sessions/${encodeURIComponent(sid)}/images`,
                {
                  method: 'POST',
                  body: draft.blob,
                  headers: { 'Content-Type': draft.blob.type },
                },
              )
              if (epoch !== this.authEpoch || sid !== this.currentSessionId) return false
              draft.remoteId = res.id
              draft.sessionId = sid
            }
            imageIds.push(draft.remoteId)
          }
        } finally {
          this.imageBusy = false
        }
      }

      const bytes = new Uint8Array(16)
      crypto.getRandomValues(bytes)
      const requestId = Array.from(bytes, v => v.toString(16).padStart(2, '0')).join('')

      const payload: PendingSubmission = {
        session: sid,
        request_id: source ? 'regenerate-' + requestId : requestId,
        ...(!useDraft ? { preserveDraft: true } : {}),
        ...(source ? { regenerate_from: source.root, source_message_id: source.anchor } : {}),
        content: text,
        mode: 'auto',
        phase: 'submitting',
        ...(this.selectedModel ? { model: this.selectedModel, thinking: this.selectedThinking } : {}),
        ...(imageIds.length ? { image_ids: imageIds } : {}),
        ...(isSupplement ? { supplement: true } : {}),
      }
      submitted = payload
      this.savePendingSubmission(payload)
      if (useDraft && this.draftText === draftAtSend) {
        this.draftText = ''
      }
      this.emit()

      const accepted = await this.client.json<TurnRecord>(
        `/api/sessions/${encodeURIComponent(sid)}/turns`,
        {
          method: 'POST',
          body: submissionBody(payload),
        },
      )

      if (epoch !== this.authEpoch || sid !== this.currentSessionId || this.pendingSubmission !== payload) return false
      this.savePendingSubmission(null)
      if (useDraft) this.clearImageDrafts(false)
      if (accepted.queue_disposition === 'current_task') {
        this.setNotice('已收到补充，当前任务结束时尚未读取的内容会排入下一轮。')
      } else if (accepted.queue_disposition === 'merge_window') {
        this.setNotice('已收到，会和刚才连发的内容一起理解。')
      } else if (accepted.queue_disposition === 'next_turn') {
        this.setNotice('已排到当前回复之后。')
      }

      if (this.history && this.history.id === sid) {
        const turns = [...this.history.turns]
        const idx = turns.findIndex(t => t.id === accepted.id)
        if (idx < 0) turns.push(accepted)
        else turns[idx] = accepted
        this.applyHistory({
          ...this.history,
          turns,
          active: accepted.status === 'running' || this.history.active,
        })
      }
      await this.refreshHistory()
      return true
    } catch (error) {
      if (epoch !== this.authEpoch) return false
      if (submitted && this.restorePendingSubmission(submitted.session)?.request_id === submitted.request_id) {
        this.savePendingSubmission(this.submissionFailure(submitted, error))
      }
      this.setNotice((error as Error).message || '发送失败，请重试。')
      return false
    } finally {
      this.isSubmitting = false
      this.emit()
      this.schedulePoll()
    }
  }

  /**
   * Direct SSE streaming path against POST /api/sessions/{id}/messages,
   * handling every probe.Agent event type cleanly.
   */
  async streamDirectMessage(content: string): Promise<void> {
    let sid = this.currentSessionId
    if (!sid) {
      const created = await this.createSession()
      sid = created.id
    }
    const controller = new AbortController()
    const overlay: LiveStreamOverlay = {
      sessionId: sid,
      text: '',
      reasoning: '',
      tools: [],
      compactionActive: false,
      startedAt: Date.now(),
    }
    this.liveOverlay = overlay
    this.emit()

    try {
      await this.client.streamSSE(
        `/api/sessions/${encodeURIComponent(sid)}/messages`,
        {
          method: 'POST',
          signal: controller.signal,
          body: JSON.stringify({ content, mode: 'auto' }),
        },
        (ev: ProbeSSEEvent) => {
          switch (ev.type) {
            case 'text_delta':
              overlay.text += ev.data.text
              break
            case 'thinking':
              if (overlay.reasoning) overlay.reasoning += '\n\n'
              break
            case 'reasoning_delta':
              overlay.reasoning += ev.data.text
              break
            case 'tool_start':
              overlay.tools = [...overlay.tools, { ...ev.data, status: 'running' }]
              break
            case 'tool_output_delta': {
              const target = overlay.tools.find(t => t.id === ev.data.id)
              if (target) {
                overlay.tools = overlay.tools.map(t =>
                  t.id === ev.data.id
                    ? { ...t, streamOutput: `${t.streamOutput || ''}${ev.data.text}` }
                    : t,
                )
              }
              break
            }
            case 'tool_result': {
              const idx = overlay.tools.findIndex(t => t.id === ev.data.id)
              if (idx >= 0) {
                overlay.tools = overlay.tools.map(t => (t.id === ev.data.id ? { ...t, ...ev.data } : t))
              } else {
                overlay.tools = [...overlay.tools, ev.data]
              }
              break
            }
            case 'compaction_start':
              overlay.compactionActive = Boolean(ev.data.active)
              break
            case 'compaction_done':
              overlay.compactionActive = false
              break
            case 'error':
              this.setNotice(ev.data.message || '生成出错')
              break
            case 'canceled':
              this.setNotice(ev.data.message || '已停止生成')
              break
            default:
              break
          }
          this.emit()
        },
      )
    } finally {
      this.liveOverlay = null
      this.emit()
      await this.refreshHistory()
    }
  }

  private submissionFailure(pending: PendingSubmission, error: unknown): PendingSubmission {
    const status = (error as { status?: number } | null)?.status ?? null
    const rejected = status !== null && status >= 400 && status < 500 && ![401, 408, 425].includes(status)
    return { ...pending, phase: rejected ? 'rejected' : 'uncertain', status }
  }

  async retryPendingSubmission(): Promise<void> {
    const pending = this.pendingSubmission
    if (!pending || pending.session !== this.currentSessionId || this.isSubmitting) return
    const epoch = this.authEpoch
    const stillPending = () => epoch === this.authEpoch && pending === this.pendingSubmission && pending.session === this.currentSessionId
    this.isSubmitting = true
    this.emit()
    try {
      await this.client.json(`/api/sessions/${encodeURIComponent(pending.session)}/turns`, {
        method: 'POST',
        body: submissionBody(pending),
      })
      if (!stillPending()) return
      this.savePendingSubmission(null)
      if (!pending.preserveDraft) this.clearSubmittedImages(pending.image_ids)
      await this.refreshHistory()
    } catch (error) {
      if (!stillPending()) return
      const failed = this.submissionFailure(pending, error)
      // A rejection of a retry cannot disprove acceptance of the original.
      if (pending.phase === 'uncertain' && failed.phase === 'rejected') {
        try {
          const receipt = await this.client.json<{ id: string }>(
            `/api/sessions/${encodeURIComponent(pending.session)}/turns/${encodeURIComponent(pending.request_id)}`,
          )
          if (!stillPending()) return
          if (receipt.id === pending.request_id) {
            this.savePendingSubmission(null)
            if (!pending.preserveDraft) this.clearSubmittedImages(pending.image_ids)
            this.setNotice('已确认上一条消息送达。')
            await this.refreshHistory()
            return
          }
          failed.phase = 'uncertain'
        } catch (lookupError) {
          if (!stillPending()) return
          if ((lookupError as { status?: number })?.status !== 404) failed.phase = 'uncertain'
        }
      }
      this.savePendingSubmission(failed)
      this.setNotice((error as Error).message || '确认提交失败。')
    } finally {
      this.isSubmitting = false
      this.emit()
      this.schedulePoll()
    }
  }

  dismissRejectedSubmissionToDraft(): void {
    if (this.pendingSubmission?.phase !== 'rejected' || this.isSubmitting) return
    if (!this.pendingSubmission.regenerate_from) this.draftText = this.draftText.trim()
      ? `${this.pendingSubmission.content}\n\n${this.draftText}`
      : this.pendingSubmission.content
    this.savePendingSubmission(null)
    this.emit()
  }

  async withdrawQueuedTurn(requestId: string): Promise<void> {
    if (!this.currentSessionId) return
    try {
      await this.client.json(
        `/api/sessions/${encodeURIComponent(this.currentSessionId)}/turns/${encodeURIComponent(requestId)}`,
        { method: 'DELETE' },
      )
      await this.refreshHistory()
    } catch (error) {
      this.setNotice((error as Error).message || '撤回失败。')
    }
  }

  async resumePausedQueue(): Promise<void> {
    if (!this.currentSessionId) return
    try {
      await this.client.json(
        `/api/sessions/${encodeURIComponent(this.currentSessionId)}/turns/resume`,
        { method: 'POST' },
      )
      await this.refreshHistory()
    } catch (error) {
      this.setNotice((error as Error).message || '恢复队列失败。')
    }
  }

  async recoverCheckpoint(): Promise<void> {
    const reqId = this.history?.recovery?.request_id
    if (!this.currentSessionId || !reqId) return
    try {
      await this.client.json(
        `/api/sessions/${encodeURIComponent(this.currentSessionId)}/turns/${encodeURIComponent(reqId)}/recover`,
        { method: 'POST' },
      )
      await this.refreshHistory()
    } catch (error) {
      this.setNotice((error as Error).message || '恢复任务失败。')
    }
  }

  async stopStreaming(): Promise<void> {
    if (!this.currentSessionId || this.isStopping) return
    this.isStopping = true
    this.emit()
    try {
      await this.client.json(`/api/sessions/${encodeURIComponent(this.currentSessionId)}/cancel`, {
        method: 'POST',
      })
      await this.refreshHistory()
    } catch (error) {
      this.setNotice((error as Error).message || '停止生成失败。')
    } finally {
      this.isStopping = false
      this.emit()
    }
  }

  async purgeTurn(turnId: string): Promise<void> {
    if (!this.currentSessionId) return
    try {
      await this.client.json(
        `/api/sessions/${encodeURIComponent(this.currentSessionId)}/turns/${encodeURIComponent(turnId)}?purge=1`,
        { method: 'DELETE' },
      )
      await this.refreshSessions()
      await this.selectSession(this.currentSessionId)
    } catch (error) {
      this.setNotice((error as Error).message || '删除轮次失败。')
    }
  }

  async resetSandbox(sessionId = this.currentSessionId || ''): Promise<Record<string, unknown> | null> {
    if (!sessionId || !this.token) return null
    return await this.client.json<Record<string, unknown>>(
      `/api/sessions/${encodeURIComponent(sessionId)}/sandbox/reset`,
      { method: 'POST' },
    )
  }

  getApprovalBinding = (_tool: ToolEvent, request: ApprovalRequest): ApprovalBinding => {
    const session = this.currentSessionId || ''
    const key = `${session}:${request.id || ''}:${request.digest}:${request.tool}`
    const state = this.approvalStates.get(key) || { resolution: 'pending', submitting: false, error: '' }
    const update = (patch: Partial<ApprovalRecordState>) => {
      this.approvalStates.set(key, { ...state, ...patch })
      this.emit()
    }
    return {
      resolution: state.resolution,
      submitting: state.submitting,
      error: state.error,
      canAllowSession: false,
      onApproveOnce: async req => {
        if (!session || state.submitting || state.resolution !== 'pending') return
        update({ submitting: true, error: '' })
        try {
          await this.client.json('/api/approvals', {
            method: 'POST',
            body: JSON.stringify({ session, tool: req.tool, digest: req.digest, id: req.id }),
          })
          update({ resolution: 'approved_once', submitting: false })
        } catch (error) {
          const rawMsg = (error as Error).message || ''
          const status = (error as { status?: number }).status
          const expired =
            status === 404 ||
            status === 409 ||
            /APPROVAL_EXPIRED|does not match|不存在|已过期|expired/i.test(rawMsg)
          update({
            submitting: false,
            error: expired
              ? '审批票据已过期或服务已重启，请重新触发操作。'
              : (rawMsg || '授权失败，请重试。'),
          })
        }
      },
      ...(request.id ? {
        onDeny: async (req: ApprovalRequest) => {
          if (!session || state.submitting || state.resolution !== 'pending') return
          update({ submitting: true, error: '' })
          try {
            await this.client.json('/api/approvals', {
              method: 'POST', body: JSON.stringify({ session, tool: req.tool, digest: req.digest, id: req.id, decision: 'deny' }),
            })
            update({ resolution: 'denied', submitting: false })
          } catch (error) {
            update({ submitting: false, error: (error as Error).message || '拒绝操作失败' })
          }
        },
      } : {}),
    }
  }

  loadImageUrl = (imageId: string): Promise<string> => {
    const sid = this.currentSessionId
    if (!sid || !SAFE_ID.test(imageId)) {
      return Promise.reject(new Error('无效图片'))
    }
    const key = `${sid}:${imageId}`
    const existing = this.imageBlobCache.get(key)
    if (existing) return existing
    const promise = (async () => {
      const response = await this.client.request(
        `/api/sessions/${encodeURIComponent(sid)}/images/${encodeURIComponent(imageId)}`,
      )
      const blob = await response.blob()
      return URL.createObjectURL(blob)
    })()
    this.imageBlobCache.set(key, promise)
    promise.catch(() => {
      this.imageBlobCache.delete(key)
    })
    return promise
  }

  private clearImageBlobCache(): void {
    for (const promise of this.imageBlobCache.values()) {
      void promise.then(url => URL.revokeObjectURL(url)).catch(() => {})
    }
    this.imageBlobCache.clear()
  }

  private resetSessionPreviews(): void {
    this.surfaceRequest++
    this.contractRequest++
    this.approvalStates.clear()
    this.liveOverlay = null
    this.clearImageBlobCache()
    this.previewImageUrl = ''
    this.surfaces = []
    this.surfaceCursor = ''
    this.surfacePages = 1
    this.contracts.clear()
    this.closeArtifactDrawer()
  }

  closeArtifactDrawer(): void {
    if (this.artifactObjectUrl) {
      URL.revokeObjectURL(this.artifactObjectUrl)
      this.artifactObjectUrl = ''
    }
    this.artifactDrawer = { open: false, title: '' }
    this.emit()
  }

  openTextInDrawer(title: string, text: string, location = '', eyebrow = '运行日志与输出'): void {
    this.closeArtifactDrawer()
    this.artifactDrawer = {
      open: true,
      title,
      eyebrow,
      location,
      text,
    }
    this.emit()
  }

  async openArtifact(artifact: ArtifactItem): Promise<void> {
    const sessionId = this.currentSessionId
    if (!sessionId || !artifact.download.startsWith('/') || artifact.download.startsWith('//')) return
    const requested = new URL(artifact.download, location.origin)
    const scoped = `/api/sessions/${encodeURIComponent(sessionId)}/`
    if (requested.origin !== location.origin || !(
      requested.pathname.startsWith(scoped + 'workspace-files/') ||
      requested.pathname.startsWith(scoped + 'images/') ||
      requested.pathname.startsWith('/api/local-agent/artifacts/')
    )) return
    const name =
      artifact.name ||
      String(artifact.ref || '').split(/[\\/]/).filter(Boolean).pop() ||
      '未命名成果'
    this.closeArtifactDrawer()
    const loading: ArtifactDrawerState = { open: true, title: name, eyebrow: '产物预览', loading: true }
    this.artifactDrawer = loading
    this.emit()
    try {
      const response = await this.client.request(requested.pathname + requested.search)
      const blob = await response.blob()
      if (this.artifactDrawer !== loading || this.currentSessionId !== sessionId) return
      const isText = (/^text\//.test(blob.type) || /\.(txt|md|csv|json|log|diff|patch|ts|tsx|go|js|css)$/i.test(name)) && blob.size <= 1024 * 1024
      const text = isText ? await blob.text() : ''
      if (this.artifactDrawer !== loading || this.currentSessionId !== sessionId) return
      const objectUrl = URL.createObjectURL(blob)
      this.artifactObjectUrl = objectUrl
      if (/^image\/(png|jpeg|gif|webp)$/.test(blob.type)) {
        this.artifactDrawer = {
          open: true,
          title: name,
          eyebrow: '图像产物',
          imageUrl: objectUrl,
          downloadUrl: objectUrl,
          downloadName: name,
        }
      } else if (isText) {
        this.artifactDrawer = {
          open: true,
          title: name,
          eyebrow: '文本预览',
          text,
          downloadUrl: objectUrl,
          downloadName: name,
        }
      } else {
        this.artifactDrawer = {
          open: true,
          title: name,
          eyebrow: '文件已准备',
          text: '该文件类型暂不支持纯文本预览，可点击下方按钮下载。',
          downloadUrl: objectUrl,
          downloadName: name,
        }
      }
    } catch (error) {
      if (this.artifactDrawer !== loading || this.currentSessionId !== sessionId) return
      this.artifactDrawer = {
        open: true,
        title: name,
        eyebrow: '产物预览',
        error: (error as Error).message || '读取失败，请稍后重试。',
      }
    }
    this.emit()
  }

  openWebSourcesDrawer(tools: ToolEvent[], initialIndex = 0): void {
    const entries = collectSources(tools)
    if (!entries.length) return
    const show = (index: number) => {
      const item = entries[index]!
      this.closeArtifactDrawer()
      this.artifactDrawer = {
        open: true,
        title: item.title || '网页来源',
        eyebrow: `网页来源 · ${index + 1} / ${entries.length}`,
        location: sourceLocation(item),
        text: item.text || '工具记录未包含网页正文，可点击下方链接打开原网页。',
        externalUrl: item.url,
        canPrev: index > 0,
        canNext: index + 1 < entries.length,
        onPrev: () => show(index - 1),
        onNext: () => show(index + 1),
      }
      this.emit()
    }
    show(Math.max(0, Math.min(initialIndex, entries.length - 1)))
  }

  openUrlInDrawer(url: string, tools: ToolEvent[] = []): void {
    const safe = sourceURL(url)
    if (!safe) return
    const entries = collectSources(tools)
    const idx = entries.findIndex(item => item.url === safe)
    if (idx >= 0) {
      this.openWebSourcesDrawer(tools, idx)
      return
    }
    this.closeArtifactDrawer()
    this.artifactDrawer = {
      open: true,
      title: safe,
      eyebrow: '外部链接',
      location: safe,
      text: '该链接未通过本轮网页读取工具抓取全文。如需访问请点击下方按钮打开原网站。',
      externalUrl: safe,
    }
    this.emit()
  }

  openCoursewareExcerptDrawer(excerpt: CoursewareExcerptData): void {
    this.openTextInDrawer(
      excerpt.document || '课件原文',
      excerpt.excerpt || '',
      '调用时保存的课件原文片段',
      '课件引用',
    )
  }

  async lookupOperationInDrawer(toolName: string, operationId: string): Promise<void> {
    const sid = this.currentSessionId
    if (!sid) return
    const kind = operationKind(toolName)
    if (kind) {
      const title = kind === 'workspace_shell' ? '命令输出' : kind === 'web_script' ? '网页任务' : '电脑作业'
      this.closeArtifactDrawer()
      this.artifactDrawer = { open: true, title, eyebrow: '工作区作业', shellJob: { session: sid, id: operationId, kind } }
      this.emit()
      return
    }
    const load = async () => {
      if (this.currentSessionId !== sid) return
      this.closeArtifactDrawer()
      const loading: ArtifactDrawerState = { open: true, title: '原作业状态', eyebrow: toolName, loading: true }
      this.artifactDrawer = loading
      this.emit()
      try {
        const result = await this.client.json<Record<string, unknown>>(
          `/api/sessions/${encodeURIComponent(sid)}/operations/${encodeURIComponent(toolName)}/${encodeURIComponent(operationId)}`,
        )
        if (this.artifactDrawer !== loading || this.currentSessionId !== sid) return
        this.artifactDrawer = {
          open: true,
          title: '原作业状态',
          eyebrow: `${toolName} · ${operationId}`,
          location: `状态：${String(result.status || '未知')}`,
          text: JSON.stringify(result, null, 2),
          onReload: () => { void load() },
        }
      } catch (error) {
        if (this.artifactDrawer !== loading || this.currentSessionId !== sid) return
        this.artifactDrawer = {
          open: true,
          title: '原作业状态',
          eyebrow: toolName,
          error: (error as Error).message || '读取失败',
          onReload: () => { void load() },
        }
      }
      this.emit()
    }
    await load()
  }

  // Image jobs live behind their own scoped endpoints and job_id rather than the
  // workspace operation drawer. Show their last confirmed state, the final
  // picture once completed, and let the same drawer reload itself.
  async openImageJob(jobId: string): Promise<void> {
    const sid = this.currentSessionId
    if (!sid || !/^[a-f0-9]{32}$/.test(jobId)) return
    this.closeArtifactDrawer()
    const loading: ArtifactDrawerState = { open: true, title: '图像作业', eyebrow: '图像作业', loading: true }
    this.artifactDrawer = loading
    this.emit()
    try {
      const result = await this.client.json<{ job_id?: string; status?: string; image_id?: string; detail?: string }>(
        `/api/sessions/${encodeURIComponent(sid)}/image-jobs/${encodeURIComponent(jobId)}`,
      )
      if (this.artifactDrawer !== loading || this.currentSessionId !== sid) return
      let imageUrl: string | undefined
      if (result.image_id && /^[a-zA-Z0-9_-]{1,128}$/.test(result.image_id)) {
        try {
          const response = await this.client.request(`/api/sessions/${encodeURIComponent(sid)}/images/${encodeURIComponent(result.image_id)}`)
          const blob = await response.blob()
          if (this.artifactDrawer !== loading || this.currentSessionId !== sid) return
          imageUrl = URL.createObjectURL(blob)
          this.artifactObjectUrl = imageUrl
        } catch {
          imageUrl = undefined
        }
      }
      const state = `状态：${result.status || '未知'}${result.detail ? ' · ' + result.detail : ''}`
      this.artifactDrawer = {
        open: true,
        title: imageUrl ? '生成的图片' : '图像作业',
        eyebrow: `图像作业 · ${jobId.slice(0, 8)}`,
        location: state,
        ...(imageUrl
          ? { imageUrl, downloadUrl: imageUrl, downloadName: `${jobId.slice(0, 8)}.png` }
          : { text: JSON.stringify(result, null, 2) }),
        onReload: () => { void this.openImageJob(jobId) },
      }
      this.emit()
    } catch (error) {
      if (this.artifactDrawer !== loading || this.currentSessionId !== sid) return
      this.artifactDrawer = {
        open: true, title: '图像作业', eyebrow: '图像作业',
        error: (error as Error).message || '读取失败',
        onReload: () => { void this.openImageJob(jobId) },
      }
      this.emit()
    }
  }

  async cancelImageJob(jobId: string): Promise<void> {
    const sid = this.currentSessionId
    if (!sid || !/^[a-f0-9]{32}$/.test(jobId)) return
    try {
      await this.client.json(`/api/sessions/${encodeURIComponent(sid)}/image-jobs/${encodeURIComponent(jobId)}/cancel`, { method: 'POST' })
    } catch (error) {
      this.setNotice((error as Error).message || '取消图像作业失败，请稍后重试。')
    }
    await this.openImageJob(jobId)
  }

  private turnCache?: { keys: unknown[]; items: MessageTurnModel[] }
  private cachedTurnModels(): MessageTurnModel[] {
    const keys = [this.history, this.contracts, this.roles, this.roleID, this.liveOverlay]
    if (!this.liveOverlay && this.turnCache && keys.every((key, i) => key === this.turnCache!.keys[i])) return this.turnCache.items
    const items = this.buildTurnModels()
    this.turnCache = { keys, items }
    return items
  }

  private buildTurnModels(): MessageTurnModel[] {
    if (!this.history) return []
    const sid = this.history.id
    const messages: ChatMessage[] = this.history.messages || []
    const turns: TurnRecord[] = this.history.turns || []
    const relevant = turns.filter(t => t.content || t.text || t.reasoning_content || t.error || t.images?.length || t.end_index > t.start_index)
    const roots = relevant.filter(t => t.batch_id === t.id && t.status !== 'withdrawn')
    const members = new Map<string, TurnRecord[]>()
    const supplementMessages = new Set(messages.filter(m => m.origin === 'supplement').map(m => m.id))
    const segmentKeys = new Map<string, string>()
    const assistantKey = (root: TurnRecord) => segmentKeys.get(root.id) || `${sid}:turn:${root.id}`
    for (const t of relevant) {
      if (t.batch_id && t.status !== 'supplement') {
        const list = members.get(t.batch_id) || []
        list.push(t)
        members.set(t.batch_id, list)
      }
    }
    for (const list of members.values()) list.sort((a, b) => a.sequence - b.sequence)

    // Index the stored ranges once instead of scanning every turn per message
    // on every refresh. Newer roots retain priority on overlapping ranges.
    const ownerByIndex = new Array<TurnRecord | undefined>(messages.length)
    const incompleteAt = new Map<number, TurnRecord[]>()
    for (const root of roots) {
      const end = root.status === 'running' ? messages.length : root.end_index
      ownerByIndex.fill(root, root.start_index, end)
      if (['failed', 'canceled', 'interrupted'].includes(root.status)) {
        const list = incompleteAt.get(end) || []
        list.push(root)
        incompleteAt.set(end, list)
      }
    }

    const out: MessageTurnModel[] = []
    const insertedIncomplete = new Set<string>()
    const newestCompleted = [...roots].filter(t => t.status === 'completed').pop()

    let activeAssistant: {
      key: string
      root?: TurnRecord
      textParts: string[]
      messageIds: string[]
      steps: ThoughtStepItem[]
      toolMap: Map<string, ToolEvent>
      images: MediaImageRef[]
      isProactive: boolean
      isInterrupted: boolean
      isStreaming: boolean
      statusText: string
      isErrorStatus: boolean
    } | null = null

    const flushAssistant = (continues = false) => {
      if (!activeAssistant) return
      const a = activeAssistant
      activeAssistant = null
      const allTools = a.steps.filter(s => s.kind === 'tool' && s.tool).map(s => s.tool!)
      const sources = collectSources(allTools)
      const root = a.root
      const anchor = root && messages[root.start_index]?.id
      const completed = root && !continues && root.status === 'completed'
      const contract = root && !continues ? this.contracts.get(root.id) : undefined
      const modelLabel = root?.model
        ? `${root.model}${{ medium: ' · 思考 中', high: ' · 思考 高', ultra: ' · 思考 超高' }[root.thinking || ''] || ''}`
        : ''
      const text = a.textParts.filter(Boolean).join('\n\n')
      out.push({
        key: a.key,
        messageIds: a.messageIds,
        role: 'assistant',
        text,
        label: this.roles.find(r => r.id === this.roleID)?.name || '助手',
        isStreaming: a.isStreaming && !continues,
        isProactive: a.isProactive,
        isInterrupted: a.isInterrupted,
        steps: a.steps,
        images: a.images,
        artifacts: contract?.artifacts || [],
        sourceCount: sources.length,
        ...(sources.length ? { onSources: () => this.openWebSourcesDrawer(allTools, 0) } : {}),
        ...(modelLabel ? { modelLabel } : {}),
        ...(root?.stats && !continues ? { stats: root.stats } : {}),
        ...(a.statusText ? { statusText: a.statusText } : {}),
        ...(a.isErrorStatus ? { isErrorStatus: true } : {}),
        continues,
        ...(completed && root ? { turnId: root.id } : {}),
        ...(completed && root && newestCompleted === root && root.end_index === messages.length && !this.history?.active ? { deleteTurnId: root.id } : {}),
        ...(completed && anchor && root.start_index >= (this.history?.ui_context_floor || 0) && !root.origin?.kind && !root?.id.startsWith('recover-checkpoint-') && !this.history?.active && !this.history?.queue_paused
          ? { canRegenerate: true, sourceMessageId: anchor } : {}),
        bubbles: this.history?.reply_rhythm === 'bubbles' && !!completed && !a.steps.length,
      })
    }

    const pushIncomplete = (root: TurnRecord) => {
      if (insertedIncomplete.has(root.id)) return
      insertedIncomplete.add(root.id)
      const end = root.status === 'running' ? messages.length : root.end_index
      const batch = members.get(root.id) || []
      for (const [offset, t] of batch.entries()) {
        if (root.start_index + offset >= end) {
          out.push({
            key: `${sid}:user:${t.id}`,
            role: 'user',
            text: t.content,
            images: t.images || [],
            statusText: root.status === 'running' ? '已接收' : '这次未完成',
          })
        }
      }
      const committed = messages.slice(root.start_index, end).filter(m => m.role === 'assistant')
      const alreadyShown = new Set(committed.flatMap(m => m.tool_calls?.map(call => call.id) ?? []))
      const remaining = (live: string | undefined, shown: string) => {
        if (!live || shown.startsWith(live)) return ''
        if (live.startsWith(shown)) return live.slice(shown.length)
        return live
      }
      const remainder = remaining(root.text, committed.map(m => m.content || '').join(''))
      const reasoning = remaining(root.reasoning_content, committed.map(m => m.reasoning_content).filter(Boolean).join('\n\n')).trimStart()
      const steps: ThoughtStepItem[] = []
      if (reasoning) {
        steps.push({
          id: `${sid}:reasoning:${root.id}`,
          kind: 'reasoning',
          reasoningText: reasoning,
          reasoningStatus: root.status === 'running' ? 'running' : 'interrupted',
        })
      }
      for (const tool of root.tools || []) {
        if (alreadyShown.has(tool.id)) continue
        const isActive = root.status === 'running'
        const event = !isActive && tool.status === 'running' ? { ...tool, status: 'unfinished' } : tool
        steps.push({
          id: `tool:${tool.id}`,
          kind: 'tool',
          tool: event,
          pending: isActive && !tool.output && !tool.error,
        })
      }
      const running = root.status === 'running'
      const statusText = running
        ? ''
        : root.status === 'canceled' || root.status === 'interrupted'
          ? '已停止生成'
          : root.error || '回复未完成'
      if (remainder || steps.length || statusText) {
        const key = assistantKey(root)
        const previous = out.at(-1)
        if (previous?.key === key && previous.role === 'assistant') {
          previous.text = [previous.text, remainder].filter(Boolean).join('\n\n')
          previous.steps = [...(previous.steps || []), ...steps]
          previous.isStreaming = running
          if (statusText) previous.statusText = statusText
          previous.isErrorStatus = root.status === 'failed'
          return
        }
        out.push({
          key,
          role: 'assistant',
          text: remainder,
          isStreaming: running,
          steps,
          statusText,
          isErrorStatus: !running && root.status === 'failed',
        })
      }
    }

    for (let index = 0; index < messages.length; index++) {
      for (const ended of incompleteAt.get(index) || []) {
        flushAssistant()
        pushIncomplete(ended)
      }
      const msg = messages[index]!
      const root = ownerByIndex[index]
      const stableKey = msg.id || String(index)
      if (msg.role === 'user') {
        flushAssistant(Boolean(root && activeAssistant?.root === root && msg.origin === 'supplement'))
        if (root && msg.origin === 'supplement') {
          segmentKeys.set(root.id, `${sid}:turn:${root.id}:after:${stableKey}`)
        }
        out.push({
          key: root ? `${sid}:user:${root.id}:${index}` : `${sid}:message:${stableKey}`,
          messageIds: [stableKey],
          role: 'user',
          text: msg.content,
          isSupplement: msg.origin === 'supplement',
          images: msg.images || [],
        })
      } else if (msg.role === 'assistant') {
        const turnKey = root ? assistantKey(root) : `${sid}:message:${stableKey}`
        if (!activeAssistant || activeAssistant.key !== turnKey) {
          flushAssistant()
          activeAssistant = {
            key: turnKey,
            ...(root ? { root } : {}),
            textParts: [],
            messageIds: [],
            steps: [],
            toolMap: new Map(),
            images: [],
            isProactive: msg.origin === 'proactive',
            isInterrupted: msg.interrupted === true,
            isStreaming: Boolean(root?.status === 'running'),
            statusText: root?.status === 'completed' && root.error ? root.error : '',
            isErrorStatus: false,
          }
        }
        activeAssistant.messageIds.push(stableKey)
        if (msg.reasoning_content) {
          activeAssistant.steps.push({
            id: `${turnKey}:r:${index}`,
            kind: 'reasoning',
            reasoningText: msg.reasoning_content,
            reasoningStatus: msg.interrupted ? 'interrupted' : 'completed',
          })
        }
        if (msg.content) {
          activeAssistant.textParts.push(msg.content)
        }
        for (const call of msg.tool_calls || []) {
          const matchedEvent = root?.tools?.find(t => t.id === call.id)
          const toolData: ToolEvent = matchedEvent || {
            id: call.id,
            name: call.function.name,
            ...(call.function.arguments ? { arguments: call.function.arguments } : {}),
            status: 'running',
          }
          activeAssistant.toolMap.set(call.id, toolData)
          activeAssistant.steps.push({
            id: `tool:${call.id}`,
            kind: 'tool',
            tool: toolData,
            pending: Boolean(root?.status === 'running' && !toolData.output && !toolData.error),
          })
        }
        if (!msg.tool_calls?.length) {
          flushAssistant(Boolean(root && index + 1 < root.end_index && messages[index + 1]?.origin === 'supplement'))
        }
      } else if (msg.role === 'tool' && activeAssistant && msg.tool_call_id) {
        const matchedEvent = activeAssistant.root?.tools?.find(t => t.id === msg.tool_call_id)
        const existingStep = activeAssistant.steps.find(s => s.kind === 'tool' && s.tool?.id === msg.tool_call_id)
        if (existingStep) {
          const updatedTool: ToolEvent = matchedEvent
            ? {
                ...matchedEvent,
                ...(matchedEvent.name === 'workspace_shell' || matchedEvent.name === 'web_script'
                  ? { receipt: msg.content }
                  : {}),
              }
            : {
                id: msg.tool_call_id,
                name: existingStep.tool?.name || 'tool',
                output: msg.content,
                error: msg.content.startsWith('Error: ') ? msg.content.slice(7) : '',
                status: msg.content.startsWith('Error: ') ? 'unfinished' : 'completed',
              }
          existingStep.tool = updatedTool
          existingStep.pending = false
          // Check generated image receipt
          if (updatedTool.name === 'image_generate' && !updatedTool.error && updatedTool.output) {
            try {
              const parsed = JSON.parse(updatedTool.output) as { image_id?: string }
              if (parsed.image_id && SAFE_ID.test(parsed.image_id)) {
                activeAssistant.images.push({ id: parsed.image_id })
              }
            } catch {
              // Ignore non-JSON output
            }
          }
        }
      }
    }
    flushAssistant()

    for (const root of roots) {
      if (root.status === 'running' || (['failed', 'canceled', 'interrupted'].includes(root.status) && root.end_index >= messages.length)) {
        pushIncomplete(root)
      }
    }

    for (const t of relevant.filter(item => item.status === 'supplement').sort((a, b) => a.sequence - b.sequence)) {
      if (t.supplement_id ? supplementMessages.has(t.supplement_id)
        : messages.some(m => m.origin === 'supplement' && m.content === t.content)) continue
      out.push({
        key: `${sid}:supplement:${t.id}`,
        role: 'user',
        text: t.content,
        isSupplement: true,
      })
    }

    const queued = relevant.filter(item => item.status === 'queued')
    // While busy, the queue sheet owns pending items. Only echo a single
    // immediately submitted message before its first active history update.
    if (queued.length === 1 && !this.history.active && !this.history.queue_paused && !this.history.recovery && !this.liveOverlay) {
      const t = queued[0]!
      out.push({
        key: `${sid}:queued:${t.id}`,
        role: 'user',
        text: t.content,
        images: t.images || [],
        statusText: '待发送',
      })
    }

    if (this.liveOverlay && this.liveOverlay.sessionId === sid) {
      const ov = this.liveOverlay
      const steps: ThoughtStepItem[] = []
      if (ov.compactionActive) {
        steps.push({ id: 'live:compaction', kind: 'compaction', compactionActive: true })
      }
      if (ov.reasoning) {
        steps.push({ id: 'live:reasoning', kind: 'reasoning', reasoningText: ov.reasoning, reasoningStatus: 'running' })
      }
      for (const tool of ov.tools) {
        steps.push({
          id: `live:tool:${tool.id}`,
          kind: 'tool',
          tool,
          pending: tool.status === 'running',
        })
      }
      out.push({
        key: `${sid}:live-sse`,
        role: 'assistant',
        text: ov.text,
        isStreaming: true,
        steps,
        elapsedMs: Date.now() - ov.startedAt,
      })
    }

    return out
  }
}

export const chatStore = new ChatStore()

export function useChatStore(): ChatSnapshot {
  return useSyncExternalStore(chatStore.subscribe, chatStore.getSnapshot, chatStore.getSnapshot)
}
