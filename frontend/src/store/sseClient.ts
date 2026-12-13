import type { ProbeSSEEvent, ProbeSSEEventMap, ProbeSSEEventName } from '../types/events.ts'

export const REMOTE_PROTOCOL_VERSION = 1

export type TransportPhase = 'connecting' | 'connected' | 'reconnecting' | 'offline'

export interface TransportState {
  protocol: number
  generation: string
  capabilities: string[]
  carrier: 'http' | 'securewire'
  phase: TransportPhase
  resync: boolean
  peerID?: string
}

export interface TransportInfoPayload {
  protocol_version?: number
  generation?: string
  capabilities?: string[]
  peer_id?: string
}

export function createTransportState(carrier: 'http' | 'securewire' = 'http'): TransportState {
  return {
    protocol: 0,
    generation: '',
    capabilities: [],
    carrier,
    phase: typeof navigator !== 'undefined' && !navigator.onLine ? 'offline' : 'connecting',
    resync: false,
  }
}

export function transportHeaders(transport: TransportState): Record<string, string> {
  const headers: Record<string, string> = {
    'X-Chat-Carrier': transport.carrier === 'securewire' ? 'securewire' : 'http',
  }
  if (transport.generation) {
    headers['X-Chat-Generation'] = transport.generation
  }
  return headers
}

export function observeTransport(transport: TransportState, response: Response): {
  changed: boolean
  previous?: string
  generation?: string
} {
  const generation = response.headers.get('X-Chat-Generation') || ''
  const protocol = Number(response.headers.get('X-Chat-Protocol') || 0)
  if (!generation || !Number.isInteger(protocol) || protocol < 1) {
    return { changed: false }
  }
  const previous = transport.generation
  transport.protocol = protocol
  transport.generation = generation
  transport.phase = 'connected'
  transport.resync = Boolean(previous && previous !== generation)
  return { changed: transport.resync, previous, generation }
}

export function adoptTransportInfo(transport: TransportState, info?: TransportInfoPayload | null): boolean {
  if (!info || info.protocol_version !== REMOTE_PROTOCOL_VERSION || typeof info.generation !== 'string') {
    return false
  }
  const previous = transport.generation
  transport.protocol = info.protocol_version
  transport.generation = info.generation
  transport.capabilities = Array.isArray(info.capabilities) ? [...info.capabilities] : []
  transport.peerID = typeof info.peer_id === 'string' ? info.peer_id : ''
  transport.phase = 'connected'
  transport.resync = Boolean(previous && previous !== info.generation)
  return transport.resync
}

export class ApiError extends Error {
  status: number
  code?: string

  constructor(message: string, status: number, code?: string) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    if (code !== undefined) this.code = code
  }
}

const KNOWN_SSE_EVENTS: ReadonlySet<ProbeSSEEventName> = new Set([
  'ready',
  'text_delta',
  'thinking',
  'reasoning_delta',
  'tool_start',
  'tool_output_delta',
  'tool_result',
  'checkpoint',
  'compaction_start',
  'compaction_done',
  'usage',
  'done',
  'canceled',
  'error',
])

/**
 * Incremental SSE frame decoder supporting CRLF/LF and arbitrary chunk boundaries.
 */
export function createSSEParser(onEvent: (event: ProbeSSEEvent) => void) {
  let buffer = ''
  let eventName = ''
  let dataLines: string[] = []

  const dispatch = () => {
    if (!dataLines.length) {
      eventName = ''
      return
    }
    const raw = dataLines.join('\n')
    const name = (eventName || 'message') as ProbeSSEEventName
    eventName = ''
    dataLines = []
    if (!KNOWN_SSE_EVENTS.has(name)) return
    try {
      const data = JSON.parse(raw) as ProbeSSEEventMap[typeof name]
      onEvent({ type: name, data } as ProbeSSEEvent)
    } catch {
      // Ignore malformed SSE JSON payload rather than crashing stream
    }
  }

  return {
    push(chunk: string) {
      buffer += chunk.replace(/\r\n?/g, '\n')
      while (true) {
        const nl = buffer.indexOf('\n')
        if (nl < 0) break
        const line = buffer.slice(0, nl)
        buffer = buffer.slice(nl + 1)
        if (line === '') {
          dispatch()
          continue
        }
        if (line.startsWith(':')) continue
        const colon = line.indexOf(':')
        const field = colon >= 0 ? line.slice(0, colon) : line
        const val = colon >= 0 ? line.slice(colon + 1).replace(/^ /, '') : ''
        if (field === 'event') eventName = val
        else if (field === 'data') dataLines.push(val)
      }
    },
    finish() {
      if (buffer.trim()) {
        this.push('\n')
      }
      dispatch()
    },
  }
}

export interface SSEClientOptions {
  getToken: () => string
  getAuthEpoch?: () => number
  getTransport: () => TransportState
  onTransportUpdate?: (resync: boolean) => void
  onRenewToken?: () => Promise<string>
  onUnauthorized?: (error: ApiError) => void
}

function checkRequestAbort(signal?: AbortSignal | null) {
  if (signal?.aborted) throw new DOMException('Request canceled', 'AbortError')
}

export class SSEClient {
  private opts: SSEClientOptions

  constructor(opts: SSEClientOptions) {
    this.opts = opts
  }

  async request(path: string, init: RequestInit & { deviceRetried?: boolean } = {}): Promise<Response> {
    checkRequestAbort(init.signal)
    const token = this.opts.getToken()
    const epoch = this.opts.getAuthEpoch?.()
    const transport = this.opts.getTransport()
    const { deviceRetried = false, headers: customHeaders, body, ...rest } = init
    let response: Response
    try {
      response = await fetch(path, {
        ...rest,
        body: body ?? null,
        cache: 'no-store',
        headers: {
          ...(token ? { Authorization: `Bearer ${token}` } : {}),
          ...transportHeaders(transport),
          ...(typeof body === 'string' ? { 'Content-Type': 'application/json' } : {}),
          ...(customHeaders as Record<string, string> | undefined),
        },
      })
    } catch (error) {
      checkRequestAbort(init.signal)
      if ((error as Error)?.name !== 'AbortError') {
        transport.phase = typeof navigator !== 'undefined' && !navigator.onLine ? 'offline' : 'reconnecting'
        this.opts.onTransportUpdate?.(false)
      }
      throw error
    }

    checkRequestAbort(init.signal)
    if (epoch !== this.opts.getAuthEpoch?.()) throw new DOMException('Login changed', 'AbortError')
    const obs = observeTransport(transport, response)
    this.opts.onTransportUpdate?.(obs.changed)

    if (response.status === 401 && !deviceRetried && this.opts.onRenewToken) {
      try {
        if (token === this.opts.getToken()) await this.opts.onRenewToken()
      } catch (renewError) {
        checkRequestAbort(init.signal)
        if (epoch !== this.opts.getAuthEpoch?.()) throw new DOMException('Login changed', 'AbortError')
        const error = renewError as { message?: string; status?: number; code?: string }
        const terminal = ['owner_login_required', 'device_not_found', 'device_revoked', 'device_pending', 'device_key_changed'].includes(error?.code || '')
        const apiErr = terminal
          ? new ApiError(error.message || '设备需要重新授权', error.status || 401, error.code)
          : new ApiError('设备续签暂时不可用，恢复连接后可重试。', 503, 'device_renewal_unavailable')
        if (terminal && token === this.opts.getToken()) this.opts.onUnauthorized?.(apiErr)
        if (!terminal) {
          transport.phase = typeof navigator !== 'undefined' && !navigator.onLine ? 'offline' : 'reconnecting'
          this.opts.onTransportUpdate?.(false)
        }
        throw apiErr
      }
      checkRequestAbort(init.signal)
      if (epoch !== this.opts.getAuthEpoch?.()) throw new DOMException('Login changed', 'AbortError')
      return this.request(path, { ...init, deviceRetried: true })
    }

    if (!response.ok) {
      const payload = (await response.json().catch(() => ({}))) as { error?: string; code?: string }
      const err = new ApiError(payload.error || `请求失败（${response.status}）`, response.status, payload.code)
      if (response.status === 401 && token === this.opts.getToken() &&
          (!deviceRetried || ['device_not_found', 'device_revoked', 'device_pending', 'device_key_changed'].includes(err.code || ''))) {
        this.opts.onUnauthorized?.(err)
      } else if (response.status === 401 && deviceRetried) {
        throw new ApiError('设备续签尚未确认，请稍后重试。', 503, 'device_renewal_unavailable')
      }
      throw err
    }

    return response
  }

  async json<T>(path: string, init: RequestInit = {}): Promise<T> {
    const response = await this.request(path, init)
    return (await response.json()) as T
  }

  /**
   * Streams probe.Agent SSE events from POST /api/sessions/{id}/messages (or GET SSE endpoints)
   * with automatic reconnect/backoff when interrupted before terminal done/canceled/error.
   */
  async streamSSE(
    path: string,
    init: RequestInit,
    onEvent: (event: ProbeSSEEvent) => void,
    options: { maxRetries?: number; retryDelayMs?: number } = {},
  ): Promise<void> {
    const maxRetries = options.maxRetries ?? 2
    const baseDelay = options.retryDelayMs ?? 800
    let attempt = 0
    let receivedTerminal = false

    while (true) {
      try {
        const response = await this.request(path, {
          ...init,
          headers: {
            Accept: 'text/event-stream',
            ...(init.headers as Record<string, string> | undefined),
          },
        })
        if (!response.body) {
          throw new ApiError('服务不支持流式读取', 500)
        }
        const reader = response.body.getReader()
        const decoder = new TextDecoder()
        const parser = createSSEParser(ev => {
          if (ev.type === 'done' || ev.type === 'canceled' || ev.type === 'error') {
            receivedTerminal = true
          }
          onEvent(ev)
        })
        while (true) {
          const { value, done } = await reader.read()
          if (done) break
          if (value) parser.push(decoder.decode(value, { stream: true }))
        }
        parser.push(decoder.decode())
        parser.finish()
        return
      } catch (error) {
        if ((error as Error)?.name === 'AbortError' || receivedTerminal) {
          throw error
        }
        if (error instanceof ApiError && error.status >= 400 && error.status < 500) {
          throw error
        }
        if (attempt >= maxRetries) {
          throw error
        }
        attempt += 1
        const transport = this.opts.getTransport()
        transport.phase = typeof navigator !== 'undefined' && !navigator.onLine ? 'offline' : 'reconnecting'
        this.opts.onTransportUpdate?.(false)
        const waitMs = Math.min(4000, baseDelay * Math.pow(2, attempt - 1))
        await new Promise<void>((resolve, reject) => {
          const timer = setTimeout(resolve, waitMs)
          init.signal?.addEventListener(
            'abort',
            () => {
              clearTimeout(timer)
              reject(new DOMException('Stream aborted', 'AbortError'))
            },
            { once: true },
          )
        })
      }
    }
  }
}
