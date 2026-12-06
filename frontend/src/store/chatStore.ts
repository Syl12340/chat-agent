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
  private draftImages: ImageDraft[] = []
  private imageBusy = false
  private isLoading = false
  private isSubmitting = false
  private isStopping = false
  private isCompacting = false
  private pendingSubmission: PendingSubmission | null = null
  private pendingMemoryCount = 0
  private surfaces: PersistentSurfaceItem[] = []
  private liveOverlay: LiveStreamOverlay | null = null
  private approvalStates = new Map<string, ApprovalRecordState>()
  private imageBlobCache = new Map<string, Promise<string>>()
  private artifactDrawer: ArtifactDrawerState = { open: false, title: '' }
  private artifactObjectUrl = ''
  private previewImageUrl = ''
  private pollTimer: ReturnType<typeof setTimeout> | null = null
  private pollAbort: AbortController | null = null
  private authEpoch = 0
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
        if (!renew || this.authKind !== 'device') throw new Error('请重新登录')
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
      turns: this.buildTurnModels(),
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
      artifactDrawer: this.artifactDrawer,
      previewImageUrl: this.previewImageUrl,
    }
    return this.cachedSnapshot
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
      Boolean(this.pendingSubmission)
    const sharedQQ =
      this.history?.channel?.platform === 'qq-official' &&
      this.history.channel.conversation_kind === 'private'
    if (waiting || sharedQQ) {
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
    this.liveOverlay = null
    this.contracts.clear()
    this.approvalStates.clear()
    this.hostTools = null
    this.pendingSubmission = null
    this.clearImageDrafts(false)
    this.clearImageBlobCache()
    this.closeArtifactDrawer()
    removeSessionStorage(TOKEN_KEY)
    removeSessionStorage(SESSION_KEY)
    removeSessionStorage(UNCONFIRMED_KEY)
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

  async refreshSurfaces(sessionId = this.currentSessionId): Promise<void> {
    if (!sessionId || !this.token) {
      this.surfaces = []
      this.emit()
      return
    }
    try {
      const res = await this.client.json<{ items?: PersistentSurfaceItem[] }>(
        `/api/sessions/${encodeURIComponent(sessionId)}/surfaces`,
      )
      if (sessionId !== this.currentSessionId) return
      this.surfaces = Array.isArray(res?.items) ? res.items : []
      this.emit()
    } catch {
      // Non-fatal: keep last confirmed surfaces while connection recovers
    }
  }

  async deleteSurface(surfaceId: string, revision: number): Promise<void> {
    const sid = this.currentSessionId
    if (!sid || !this.token) return
    try {
      await this.client.json(
        `/api/sessions/${encodeURIComponent(sid)}/surfaces/${encodeURIComponent(surfaceId)}?revision=${encodeURIComponent(String(revision))}`,
        { method: 'DELETE' },
      )
      if (sid === this.currentSessionId) await this.refreshSurfaces(sid)
    } catch (error) {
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
    this.sessions = await this.client.json<SessionInfo[]>('/api/sessions')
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
    const item = await this.client.json<SessionInfo>('/api/sessions', {
      method: 'POST',
      body: JSON.stringify({ role_id: 'companion' }),
    })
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
    if (this.isLoading || this.isSubmitting || this.history?.active) return
    this.cancelPoll()
    this.sessionEpoch++
    this.clearImageDrafts(true)
    this.surfaces = []
    this.isLoading = true
    this.noticeText = ''
    this.emit()
    try {
      await this.createSession()
      this.pendingSubmission = null
      this.schedulePoll()
    } catch (error) {
      this.setNotice((error as Error).message || '创建新会话失败。')
    } finally {
      this.isLoading = false
      this.emit()
    }
  }

  async selectSession(id: string): Promise<void> {
    if (this.isSubmitting || this.isCompacting) return
    const epoch = ++this.sessionEpoch
    this.cancelPoll()
    this.clearImageDrafts(true)
    this.surfaces = []
    this.isLoading = true
    this.noticeText = ''
    this.emit()
    try {
      const history = await this.client.json<SessionHistoryPayload>(`/api/sessions/${encodeURIComponent(id)}/messages`)
      if (epoch !== this.sessionEpoch || !this.token) return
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
      if (epoch === this.sessionEpoch) {
        this.setNotice((error as Error).message || '读取会话失败。')
      }
    } finally {
      if (epoch === this.sessionEpoch) {
        this.isLoading = false
        this.emit()
      }
    }
  }

  async deleteSession(item: SessionInfo): Promise<void> {
    try {
      await this.client.json(`/api/sessions/${encodeURIComponent(item.id)}`, { method: 'DELETE' })
      this.sessions = this.sessions.filter(s => s.id !== item.id)
      if (this.currentSessionId === item.id) {
        this.cancelPoll()
        this.currentSessionId = null
        this.history = null
        this.surfaces = []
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
      const value = await this.client.json<SessionHistoryPayload>(
        `/api/sessions/${encodeURIComponent(sid)}/messages`,
        { signal: controller.signal },
      )
      if (epoch !== this.sessionEpoch || sid !== this.currentSessionId) return
      this.pollFailures = 0
      const prevActive = Boolean(this.history?.active)
      this.applyHistory(value)
      void this.syncContracts(sid)
      void this.refreshSurfaces(sid)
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
          item.content === pending.content &&
          item.mode === pending.mode,
      )
      if (matched) {
        this.pendingSubmission = null
        removeSessionStorage(UNCONFIRMED_KEY)
        this.noticeText = ''
      }
    }
    this.emit()
  }

  private async syncContracts(sid: string): Promise<void> {
    try {
      const tasks = await this.client.json<Array<{ id: string; runs?: Array<{ operations?: Array<{ artifacts?: ArtifactItem[] }> }> }>>(
        `/api/sessions/${encodeURIComponent(sid)}/tasks`,
      )
      if (sid !== this.currentSessionId) return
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

  private restorePendingSubmission(sid: string): PendingSubmission | null {
    try {
      const value = JSON.parse(readSessionStorage(UNCONFIRMED_KEY) || 'null') as PendingSubmission | null
      if (
        !value ||
        value.session !== sid ||
        !SAFE_ID.test(value.request_id) ||
        typeof value.content !== 'string'
      ) {
        return null
      }
      return value
    } catch {
      return null
    }
  }

  private savePendingSubmission(item: PendingSubmission | null): void {
    this.pendingSubmission = item
    if (item) writeSessionStorage(UNCONFIRMED_KEY, JSON.stringify(item))
    else removeSessionStorage(UNCONFIRMED_KEY)
  }

  async sendTurn(options: { supplement?: boolean; contentOverride?: string } = {}): Promise<boolean> {
    const text = (options.contentOverride ?? this.draftText).trim()
    const isSupplement = Boolean(options.supplement)
    if ((!text && !this.draftImages.length) || !this.token || this.isLoading || this.isCompacting || this.isSubmitting) {
      return false
    }
    if (isSupplement && (!this.history?.active || !text || this.draftImages.length)) {
      return false
    }
    if (new TextEncoder().encode(text).length > 65536) {
      this.setNotice('消息过长，请缩短到 64 KiB 以内。')
      return false
    }

    this.isSubmitting = true
    this.noticeText = ''
    this.emit()

    try {
      let sid = this.currentSessionId
      if (!sid) {
        const created = await this.createSession()
        sid = created.id
      }

      const imageIds: string[] = []
      if (this.draftImages.length > 0) {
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
        request_id: requestId,
        content: text,
        mode: 'auto',
        phase: 'submitting',
        ...(this.selectedModel ? { model: this.selectedModel, thinking: this.selectedThinking } : {}),
        ...(imageIds.length ? { image_ids: imageIds } : {}),
        ...(isSupplement ? { supplement: true } : {}),
      }
      this.savePendingSubmission(payload)
      if (options.contentOverride === undefined) {
        this.draftText = ''
      }
      this.emit()

      const accepted = await this.client.json<TurnRecord>(
        `/api/sessions/${encodeURIComponent(sid)}/turns`,
        {
          method: 'POST',
          body: JSON.stringify({
            request_id: payload.request_id,
            content: payload.content,
            mode: payload.mode,
            ...(payload.model ? { model: payload.model, thinking: payload.thinking } : {}),
            ...(payload.image_ids ? { image_ids: payload.image_ids } : {}),
            ...(payload.supplement ? { supplement: true } : {}),
          }),
        },
      )

      this.savePendingSubmission(null)
      this.clearImageDrafts(false)
      if (accepted.queue_disposition === 'current_task') {
        this.setNotice('已补充提示到当前任务，模型将在下一步读取。')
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
      const status = (error as { status?: number })?.status ?? null
      if (this.pendingSubmission) {
        this.savePendingSubmission({
          ...this.pendingSubmission,
          phase: status && status < 500 ? 'rejected' : 'uncertain',
          status,
        })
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

  async retryPendingSubmission(): Promise<void> {
    const pending = this.pendingSubmission
    if (!pending || !this.currentSessionId || this.isSubmitting) return
    this.isSubmitting = true
    this.emit()
    try {
      await this.client.json(`/api/sessions/${encodeURIComponent(pending.session)}/turns`, {
        method: 'POST',
        body: JSON.stringify({
          request_id: pending.request_id,
          content: pending.content,
          mode: pending.mode,
          ...(pending.model ? { model: pending.model, thinking: pending.thinking } : {}),
          ...(pending.image_ids ? { image_ids: pending.image_ids } : {}),
          ...(pending.supplement ? { supplement: true } : {}),
        }),
      })
      this.savePendingSubmission(null)
      await this.refreshHistory()
    } catch (error) {
      this.setNotice((error as Error).message || '确认提交失败。')
    } finally {
      this.isSubmitting = false
      this.emit()
    }
  }

  dismissRejectedSubmissionToDraft(): void {
    if (!this.pendingSubmission) return
    this.draftText = this.draftText.trim()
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

  private buildTurnModels(): MessageTurnModel[] {
    if (!this.history) return []
    const sid = this.history.id
    const messages: ChatMessage[] = this.history.messages || []
    const turns: TurnRecord[] = this.history.turns || []
    const relevant = turns.filter(t => t.content || t.text || t.reasoning_content || t.error || t.images?.length)
    const roots = relevant.filter(t => t.batch_id === t.id && t.status !== 'withdrawn')
    const members = new Map<string, TurnRecord[]>()
    for (const t of relevant) {
      if (t.batch_id) {
        const list = members.get(t.batch_id) || []
        list.push(t)
        members.set(t.batch_id, list)
      }
    }
    for (const list of members.values()) list.sort((a, b) => a.sequence - b.sequence)

    const ownerOf = (index: number) =>
      [...roots].reverse().find(r => index >= r.start_index && (r.status === 'running' || index < r.end_index))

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

    const flushAssistant = () => {
      if (!activeAssistant) return
      const a = activeAssistant
      activeAssistant = null
      const allTools = a.steps.filter(s => s.kind === 'tool' && s.tool).map(s => s.tool!)
      const sources = collectSources(allTools)
      const root = a.root
      const contract = root ? this.contracts.get(root.id) : undefined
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
        isStreaming: a.isStreaming,
        isProactive: a.isProactive,
        isInterrupted: a.isInterrupted,
        steps: a.steps,
        images: a.images,
        artifacts: contract?.artifacts || [],
        sourceCount: sources.length,
        ...(sources.length ? { onSources: () => this.openWebSourcesDrawer(allTools, 0) } : {}),
        ...(modelLabel ? { modelLabel } : {}),
        ...(root?.stats ? { stats: root.stats } : {}),
        ...(a.statusText ? { statusText: a.statusText } : {}),
        ...(a.isErrorStatus ? { isErrorStatus: true } : {}),
        canRegenerate: Boolean(!a.isStreaming && root && root.status === 'completed'),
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
      const committed = messages
        .slice(root.start_index, end)
        .filter(m => m.role === 'assistant')
        .map(m => m.content || '')
        .join('')
      const remainder = root.text?.startsWith(committed) ? root.text.slice(committed.length) : root.text || ''
      const steps: ThoughtStepItem[] = []
      if (root.reasoning_content) {
        steps.push({
          id: `${sid}:reasoning:${root.id}`,
          kind: 'reasoning',
          reasoningText: root.reasoning_content,
          reasoningStatus: root.status === 'running' ? 'running' : 'interrupted',
        })
      }
      for (const tool of root.tools || []) {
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
        out.push({
          key: `${sid}:turn:${root.id}`,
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
      for (const root of roots) {
        if (['failed', 'canceled', 'interrupted'].includes(root.status) && root.end_index === index) {
          flushAssistant()
          pushIncomplete(root)
        }
      }
      const msg = messages[index]!
      const root = ownerOf(index)
      const stableKey = msg.id || String(index)
      if (msg.role === 'user') {
        flushAssistant()
        const canDelete = Boolean(
          newestCompleted &&
          newestCompleted.end_index === messages.length &&
          index === newestCompleted.start_index,
        )
        out.push({
          key: root ? `${sid}:user:${root.id}:${index}` : `${sid}:message:${stableKey}`,
          messageIds: [stableKey],
          role: 'user',
          text: msg.content,
          images: msg.images || [],
          canDeleteTurn: canDelete,
          ...(root && canDelete ? { deleteTurnId: root.id } : {}),
        })
      } else if (msg.role === 'assistant') {
        const turnKey = root ? `${sid}:turn:${root.id}` : `${sid}:message:${stableKey}`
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
          flushAssistant()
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
      out.push({
        key: `${sid}:supplement:${t.id}`,
        role: 'user',
        text: t.content,
        isSupplement: true,
      })
    }

    for (const t of relevant.filter(item => item.status === 'queued').sort((a, b) => a.sequence - b.sequence)) {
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
