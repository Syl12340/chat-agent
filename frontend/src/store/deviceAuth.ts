const toBase64 = (bytes: ArrayBuffer | Uint8Array) =>
  btoa(String.fromCharCode(...new Uint8Array(bytes)))
const fromBase64 = (value: string) =>
  Uint8Array.from(atob(value), c => c.charCodeAt(0))
const isDigest = (value: unknown): value is string =>
  typeof value === 'string' && /^[0-9a-f]{64}$/.test(value)

function browserName(): string {
  const ua = navigator.userAgent
  const hit = [/Android/i, /iPhone|iPad/i, /Windows/i, /Macintosh/i, /Linux/i].find(p => p.test(ua))?.source
  const platform = hit === 'iPhone|iPad' ? 'iOS' : hit === 'Macintosh' ? 'macOS' : hit
  return platform ? `${platform} 浏览器` : '浏览器设备'
}

function derSignature(raw: ArrayBuffer): Uint8Array {
  const integer = (value: Uint8Array) => {
    const a = Array.from(value)
    while (a.length > 1 && a[0] === 0) a.shift()
    if ((a[0] ?? 0) & 128) a.unshift(0)
    return [2, a.length, ...a]
  }
  const bytes = new Uint8Array(raw)
  const r = integer(bytes.slice(0, 32))
  const s = integer(bytes.slice(32))
  return new Uint8Array([48, r.length + s.length, ...r, ...s])
}

async function openBrowserIdentity() {
  const db = await new Promise<IDBDatabase>((resolve, reject) => {
    const req = indexedDB.open('chat-agent-device', 1)
    req.onupgradeneeded = () => req.result.createObjectStore('identity')
    req.onsuccess = () => resolve(req.result)
    req.onerror = () => reject(new Error('无法打开本机设备存储'))
  })
  const read = <T,>(name: string) =>
    new Promise<T>((resolve, reject) => {
      const tx = db.transaction('identity')
      const q = tx.objectStore('identity').get(name)
      q.onsuccess = () => resolve(q.result as T)
      q.onerror = () => reject(new Error('无法读取设备身份'))
    })
  const write = (entries: Array<[string, unknown]>) =>
    new Promise<void>((resolve, reject) => {
      const tx = db.transaction('identity', 'readwrite')
      const store = tx.objectStore('identity')
      for (const [k, v] of entries) store.add(v, k)
      tx.oncomplete = () => resolve()
      tx.onabort = () => reject(new Error('设备身份写入冲突'))
    })
  try {
    let pair = await read<CryptoKeyPair | undefined>('p256')
    let slot = await read<Uint8Array | undefined>('slot-v1')
    const entries: Array<[string, unknown]> = []
    if (!pair?.privateKey || !pair.publicKey) {
      pair = await crypto.subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, false, ['sign', 'verify'])
      entries.push(['p256', pair])
    }
    if (!(slot instanceof Uint8Array) || slot.length !== 32) {
      slot = crypto.getRandomValues(new Uint8Array(32))
      entries.push(['slot-v1', slot])
    }
    if (entries.length) {
      try {
        await write(entries)
      } catch {
        // Race with another tab
      }
      pair = await read<CryptoKeyPair>('p256')
      slot = await read<Uint8Array>('slot-v1')
    }
    return { pair: pair!, slot: slot! }
  } finally {
    db.close()
  }
}

async function deviceSlot(serverID: string, seed: Uint8Array, kind = 'web'): Promise<string> {
  const prefix = new TextEncoder().encode(`chat-agent-device-slot-v1\n${kind}\n${serverID}\n`)
  const input = new Uint8Array(prefix.length + seed.length)
  input.set(prefix)
  input.set(seed, prefix.length)
  const digest = await crypto.subtle.digest('SHA-256', input)
  return Array.from(new Uint8Array(digest), v => v.toString(16).padStart(2, '0')).join('')
}

async function publicJSON<T>(path: string, body: unknown, signal?: AbortSignal): Promise<T> {
  const res = await fetch(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
    cache: 'no-store',
    ...(signal ? { signal } : {}),
  })
  const payload = (await res.json().catch(() => ({}))) as T & { error?: string; code?: string }
  if (!res.ok) {
    const err = new Error(payload.error || `设备连接失败（${res.status}）`) as Error & {
      status?: number
      code?: string
    }
    err.status = res.status
    if (payload.code) err.code = payload.code
    throw err
  }
  return payload
}

interface DeviceKey {
  device_id: string
  public_key: string
  slot_id?: string
  name?: string
  suspended?: boolean
}

export interface DeviceRecord {
  id: string
  name: string
  status: 'pending' | 'approved' | 'revoked'
  revision: number
  admin?: boolean
}

interface AndroidDeviceBridge {
  identity: (server: string, device?: string) => Promise<DeviceKey>
  candidates?: (server: string) => Promise<string[] | { candidates?: string[] }>
  sign: (payload: string) => Promise<{ signature: string }>
  remember?: (server: string, device: string) => Promise<void>
}

export interface DeviceIdentity extends DeviceKey {
  server_id: string
  sign: (encoded: string, bytes: Uint8Array<ArrayBuffer>) => Promise<string>
  remember?: () => Promise<void>
}

function androidBridge(): AndroidDeviceBridge | undefined {
  return (window as Window & { ChatAndroidDevice?: AndroidDeviceBridge }).ChatAndroidDevice
}

async function waitAndroidBridge(signal?: AbortSignal): Promise<AndroidDeviceBridge> {
  let bridge = androidBridge()
  if (bridge) return bridge
  await new Promise<void>(resolve => {
    const done = () => {
      clearTimeout(timeout)
      window.removeEventListener('chat-native-ready', done)
      signal?.removeEventListener('abort', done)
      resolve()
    }
    const timeout = setTimeout(done, 5000)
    window.addEventListener('chat-native-ready', done)
    signal?.addEventListener('abort', done, { once: true })
    if (signal?.aborted) done()
  })
  checkActive(signal)
  bridge = androidBridge()
  if (!bridge) throw new Error('Android 客户端的设备签名服务尚未就绪，请刷新页面后重试。')
  return bridge
}

function checkActive(signal?: AbortSignal) {
  if (signal?.aborted) throw new DOMException('设备连接已取消', 'AbortError')
}

export async function resolveDeviceIdentity(signal?: AbortSignal): Promise<DeviceIdentity> {
  const native = /ChatAgentAndroid\//.test(navigator.userAgent)
  if (!native && (!window.isSecureContext || !globalThis.crypto?.subtle || !window.indexedDB)) {
    throw new Error('浏览器设备登录需要 HTTPS 或本机地址。手机可通过 Android App 的加密连接登录。')
  }
  const { server_id } = await publicJSON<{ server_id: string }>('/api/device/resolve', { candidates: [] }, signal)
  if (!isDigest(server_id)) throw new Error('服务器设备身份无效')
  if (native) {
    const bridge = await waitAndroidBridge(signal)
    const reply = await bridge.candidates?.(server_id)
    checkActive(signal)
    const candidates = [...new Set((Array.isArray(reply) ? reply : reply?.candidates ?? []).filter(isDigest))].slice(0, 40)
    let selected = ''
    if (candidates.length) {
      const found = await publicJSON<{ server_id: string; device_id: string }>('/api/device/resolve', { candidates }, signal)
      if (found.server_id !== server_id || (found.device_id && !candidates.includes(found.device_id))) {
        throw new Error('服务器设备身份发生变化，请重新连接')
      }
      selected = found.device_id
    }
    const key = await bridge.identity(server_id, selected || undefined)
    checkActive(signal)
    if (!isDigest(key.device_id) || !key.public_key || (selected && selected !== key.device_id)) {
      throw new Error('Android 设备密钥与查询结果不一致')
    }
    return {
      ...key,
      server_id,
      sign: async encoded => (await bridge.sign(encoded)).signature,
      remember: async () => { await bridge.remember?.(server_id, key.device_id) },
    }
  }
  const { pair, slot } = await openBrowserIdentity()
  checkActive(signal)
  if (!pair?.privateKey || !pair.publicKey || !(slot instanceof Uint8Array) || slot.length !== 32) {
    throw new Error('无法读取当前浏览器的设备密钥')
  }
  const spki = await crypto.subtle.exportKey('spki', pair.publicKey)
  const digest = await crypto.subtle.digest('SHA-256', spki)
  return {
    device_id: Array.from(new Uint8Array(digest), v => v.toString(16).padStart(2, '0')).join(''),
    public_key: toBase64(spki),
    name: browserName(),
    slot_id: await deviceSlot(server_id, slot),
    server_id,
    sign: async (_encoded, bytes) => toBase64(derSignature(await crypto.subtle.sign(
      { name: 'ECDSA', hash: 'SHA-256' }, pair.privateKey, bytes,
    ))),
  }
}

export async function registerDeviceIdentity(identity: DeviceIdentity, name = '', signal?: AbortSignal, claim?: string): Promise<DeviceRecord> {
  const registration = await publicJSON<{ device: DeviceRecord; server_id: string }>('/api/device/register', {
    public_key: identity.public_key,
    name: (name.trim() || identity.name || '我的设备').slice(0, 80),
    ...(isDigest(identity.slot_id) ? { slot_id: identity.slot_id } : {}),
    ...(claim ? { claim_code: claim } : {}),
  }, signal)
  if (registration.server_id !== identity.server_id || registration.device?.id !== identity.device_id) {
    throw new Error('服务器返回了其他设备的登记记录')
  }
  return registration.device
}

export async function verifyDeviceIdentity(identity: DeviceIdentity, signal?: AbortSignal): Promise<string> {
  const challenge = await publicJSON<{ server_id: string; challenge_id: string; payload: string; expires_at: string }>(
    '/api/device/challenge', { device_id: identity.device_id }, signal,
  )
  const payload = fromBase64(challenge.payload)
  const lines = new TextDecoder('utf-8', { fatal: true }).decode(payload).split('\n')
  if (challenge.server_id !== identity.server_id || lines.length !== 6 || lines[0] !== 'chat-agent-device-v1' ||
      lines[1] !== challenge.server_id || lines[2] !== identity.device_id ||
      lines[3] !== challenge.challenge_id || lines[5] !== challenge.expires_at) {
    throw new Error('服务器身份请求格式无效')
  }
  checkActive(signal)
  const signature = await identity.sign(challenge.payload, payload)
  checkActive(signal)
  const result = await publicJSON<{ token: string; server_id: string; device: DeviceRecord }>('/api/device/verify', {
    device_id: identity.device_id,
    challenge_id: challenge.challenge_id,
    signature,
    ...(isDigest(identity.slot_id) ? { slot_id: identity.slot_id } : {}),
  }, signal)
  if (!result.token?.startsWith('dvc1_') || result.server_id !== identity.server_id || result.device?.id !== identity.device_id) {
    throw new Error('设备会话与签名身份不一致')
  }
  checkActive(signal)
  await identity.remember?.()
  checkActive(signal)
  return result.token
}

const PAUSED_KEY = 'chat-agent-device-paused'

export function deviceLoginPaused(): boolean {
  try { return localStorage.getItem(PAUSED_KEY) === '1' } catch { return false }
}

export function setDeviceLoginPaused(paused: boolean) {
  try {
    if (paused) localStorage.setItem(PAUSED_KEY, '1')
    else localStorage.removeItem(PAUSED_KEY)
  } catch { /* Android also persists suspension in its native device store. */ }
}

export function deviceErrorCode(error: unknown): string {
  return (error as { code?: string } | null)?.code || ''
}
