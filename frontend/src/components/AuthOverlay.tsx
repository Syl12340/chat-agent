import { useEffect, useRef, useState } from 'react'
import clsx from 'clsx'
import css from './Modals.module.css'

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

async function publicJSON<T>(path: string, body: unknown): Promise<T> {
  const res = await fetch(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
    cache: 'no-store',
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

export interface AuthOverlayProps {
  onConnected: (token: string, kind: 'owner' | 'device') => Promise<void>
  registerRenewHook: (renew: () => Promise<string>) => void
}

export function AuthOverlay({ onConnected, registerRenewHook }: AuthOverlayProps) {
  const [deviceName, setDeviceName] = useState('')
  const [fingerprint, setFingerprint] = useState('准备中…')
  const [authState, setAuthState] = useState('准备连接这台设备。')
  const [error, setError] = useState('')
  const [adminOpen, setAdminOpen] = useState(false)
  const [accessToken, setAccessToken] = useState('')
  const [busy, setBusy] = useState(false)
  const pairRef = useRef<CryptoKeyPair | null>(null)
  const retryRef = useRef<ReturnType<typeof setTimeout> | null>(null)

  const resolveIdentity = async () => {
    const native = /ChatAgentAndroid\//.test(navigator.userAgent)
    let serverID = ''
    try {
      const discovered = await publicJSON<{ server_id?: string }>('/api/device/resolve', { candidates: [] })
      if (isDigest(discovered.server_id)) serverID = discovered.server_id
    } catch {
      // Ignore 404 when no devices registered yet
    }

    if (native) {
      const win = window as unknown as {
        ChatAndroidDevice?: {
          identity: (s?: string, d?: string) => Promise<{ device_id: string; public_key: string; name?: string; slot_id?: string }>
          candidates?: (s: string) => Promise<string[] | { candidates?: string[] }>
          sign: (payload: string) => Promise<{ signature: string }>
          remember?: (s: string, d: string) => Promise<void>
        }
      }
      if (!win.ChatAndroidDevice) {
        await new Promise<void>(resolve => {
          const timer = setTimeout(resolve, 4000)
          window.addEventListener(
            'chat-native-ready',
            () => {
              clearTimeout(timer)
              resolve()
            },
            { once: true },
          )
        })
      }
      if (!win.ChatAndroidDevice) throw new Error('请更新 Android 客户端以启用设备鉴权')
      const id = await win.ChatAndroidDevice.identity(serverID || undefined)
      return { ...id, server_id: serverID, native: true, bridge: win.ChatAndroidDevice }
    }

    if (!window.isSecureContext || !crypto.subtle || !window.indexedDB) {
      throw new Error('设备注册需要 HTTPS 或本机安全连接')
    }
    const browser = await openBrowserIdentity()
    pairRef.current = browser.pair
    const spki = await crypto.subtle.exportKey('spki', browser.pair.publicKey)
    const digest = await crypto.subtle.digest('SHA-256', spki)
    const device_id = Array.from(new Uint8Array(digest), v => v.toString(16).padStart(2, '0')).join('')
    const slot_id = serverID ? await deviceSlot(serverID, browser.slot) : ''
    return {
      device_id,
      public_key: toBase64(spki),
      name: browserName(),
      slot_id,
      server_id: serverID,
      native: false,
      bridge: null,
    }
  }

  const issueToken = async (enroll: boolean): Promise<string> => {
    const id = await resolveIdentity()
    setFingerprint(id.device_id.match(/.{1,8}/g)?.join(' ') || id.device_id)
    if (!deviceName && id.name) setDeviceName(id.name)

    const requestChallenge = () =>
      publicJSON<{ server_id: string; challenge_id: string; payload: string; expires_at: string }>(
        '/api/device/challenge',
        { device_id: id.device_id },
      )

    let challenge
    try {
      challenge = await requestChallenge()
    } catch (err) {
      const code = (err as { code?: string }).code
      if (code !== 'device_not_found' || !enroll) throw err
      const reg = await publicJSON<{ device: { status: string }; server_id: string }>('/api/device/register', {
        public_key: id.public_key,
        name: (deviceName || id.name || '我的设备').trim(),
        ...(isDigest(id.slot_id) ? { slot_id: id.slot_id } : {}),
      })
      if (reg.device?.status === 'pending') {
        const pendingErr = new Error('设备已登记，等待管理员授权；批准后会自动连接。') as Error & { code?: string }
        pendingErr.code = 'device_pending'
        throw pendingErr
      }
      challenge = await requestChallenge()
    }

    setAuthState('正在确认设备身份…')
    const payloadBytes = fromBase64(challenge.payload)
    const signature = id.native && id.bridge
      ? (await id.bridge.sign(challenge.payload)).signature
      : toBase64(derSignature(await crypto.subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, pairRef.current!.privateKey, payloadBytes)))

    const result = await publicJSON<{ token: string; server_id: string }>('/api/device/verify', {
      device_id: id.device_id,
      challenge_id: challenge.challenge_id,
      signature,
      ...(isDigest(id.slot_id) ? { slot_id: id.slot_id } : {}),
    })
    if (id.native && id.bridge?.remember && id.server_id) {
      await id.bridge.remember(id.server_id, id.device_id).catch(() => {})
    }
    return result.token
  }

  const connectDevice = async (automatic = false) => {
    setBusy(true)
    setError('')
    try {
      setAuthState('正在检查设备授权…')
      const token = await issueToken(!automatic)
      await onConnected(token, 'device')
    } catch (err) {
      const msg = (err as Error).message || '设备连接失败'
      const code = (err as { code?: string }).code
      if (code === 'device_pending') {
        setAuthState(msg)
        if (!retryRef.current) {
          retryRef.current = setTimeout(() => {
            retryRef.current = null
            void connectDevice(true)
          }, 30000)
        }
      } else if (automatic && code === 'device_not_found') {
        setAuthState('准备连接这台设备，点击下方按钮申请连接。')
      } else {
        setAuthState(msg)
      }
    } finally {
      setBusy(false)
    }
  }

  useEffect(() => {
    registerRenewHook(() => issueToken(false))
    void connectDevice(true)
    return () => {
      if (retryRef.current) clearTimeout(retryRef.current)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const submitAdmin = async (event: React.FormEvent) => {
    event.preventDefault()
    const token = accessToken.trim()
    if (!token || busy) return
    setBusy(true)
    setError('')
    try {
      await onConnected(token, 'owner')
    } catch (err) {
      const status = (err as { status?: number }).status
      setError(status === 401 ? '口令不正确，请再试一次。' : '无法连接服务，请确认服务已启动且网络可用。')
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className={css.overlay} role="dialog" aria-modal="true" aria-labelledby="spa-login-title">
      <div className={css.card}>
        <div className={css.row}>
          <img src="/icon-192.png" width={44} height={44} alt="" style={{ borderRadius: 10 }} />
          <div>
            <h1 id="spa-login-title" style={{ margin: 0, fontSize: 20 }}>欢迎来到 chat-agent</h1>
            <p className={css.muted}>随时有话可说 · 个人 AI 助手</p>
          </div>
        </div>

        <label className={css.field}>
          <span>设备名称</span>
          <input
            type="text"
            maxLength={80}
            placeholder="例如：我的手机"
            value={deviceName}
            onChange={e => setDeviceName(e.target.value)}
          />
        </label>

        <div className={css.field}>
          <span className={css.muted}>设备公开指纹</span>
          <code className={css.codeBox}>{fingerprint}</code>
        </div>

        <p className={css.muted} role="status">{authState}</p>

        <button
          type="button"
          className={clsx(css.btn, css.btnPrimary)}
          disabled={busy}
          onClick={() => void connectDevice(false)}
        >
          {busy ? '正在连接…' : '连接设备'}
        </button>

        <button
          type="button"
          className={css.btn}
          onClick={() => setAdminOpen(prev => !prev)}
        >
          {adminOpen ? '收起管理员入口' : '管理员维护入口'}
        </button>

        {adminOpen && (
          <form onSubmit={e => void submitAdmin(e)} className={css.section}>
            <label className={css.field}>
              <span>访问口令</span>
              <input
                type="password"
                autoComplete="current-password"
                placeholder="输入管理员访问口令"
                value={accessToken}
                onChange={e => setAccessToken(e.target.value)}
              />
            </label>
            <button type="submit" className={clsx(css.btn, css.btnPrimary)} disabled={busy || !accessToken.trim()}>
              进入管理 →
            </button>
          </form>
        )}

        {error && <p className={css.error} role="alert">{error}</p>}
      </div>
    </div>
  )
}
