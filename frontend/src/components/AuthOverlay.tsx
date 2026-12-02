import { useEffect, useRef, useState } from 'react'
import clsx from 'clsx'
import css from './Modals.module.css'
import { deviceErrorCode, deviceLoginPaused, registerDeviceIdentity, resolveDeviceIdentity, verifyDeviceIdentity } from '../store/deviceAuth.ts'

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
  const retry = useRef<ReturnType<typeof setTimeout> | null>(null)
  const attempt = useRef<AbortController | null>(null)

  const stopAttempt = () => {
    if (retry.current !== null) clearTimeout(retry.current)
    retry.current = null
    attempt.current?.abort()
  }

  const connectDevice = async (automatic: boolean, launch?: { token?: string; claim?: string }) => {
    stopAttempt()
    const controller = new AbortController()
    attempt.current = controller
    const { signal } = controller
    setBusy(true)
    setError('')
    setAuthState('正在检查设备授权…')
    try {
      const identity = await resolveDeviceIdentity(signal)
      if (signal.aborted) return
      setFingerprint(identity.device_id.match(/.{1,8}/g)?.join(' ') || identity.device_id)
      setDeviceName(current => current || identity.name || '')
      if (automatic && !launch?.claim && (identity.suspended || deviceLoginPaused())) {
        setAuthState('已退出登录。点击「连接设备」即可重新进入。')
        return
      }
      if (launch?.claim) {
        try {
          await registerDeviceIdentity(identity, deviceName, signal, launch.claim)
        } catch (err) {
          if (deviceErrorCode(err) !== 'instance_already_claimed') throw err
        }
      }
      let token
      try {
        token = await verifyDeviceIdentity(identity, signal)
      } catch (err) {
        if (deviceErrorCode(err) !== 'device_not_found' || automatic) throw err
        await registerDeviceIdentity(identity, deviceName, signal)
        token = await verifyDeviceIdentity(identity, signal)
      }
      if (!signal.aborted) await onConnected(token, 'device')
    } catch (err) {
      if (signal.aborted) return
      const code = deviceErrorCode(err)
      if (launch?.token && (code === 'device_not_found' || code === 'device_pending')) {
        try {
          await onConnected(launch.token, 'owner')
          return
        } catch (error) {
          if (!signal.aborted) setAuthState((error as Error).message || '本机口令登录失败。')
          return
        }
      }
      if (code === 'device_pending') {
        setAuthState('设备已登记。请在已登录设备的「设置 → 通用与外观 → 信任设备」中批准。')
        retry.current = setTimeout(() => void connectDevice(true), 30000)
      } else if (automatic && code === 'device_not_found') {
        setAuthState('此设备尚未登记。点击「连接设备」申请信任。')
      } else {
        setAuthState((err as Error).message || '设备连接失败。')
      }
    } finally {
      if (!signal.aborted) setBusy(false)
    }
  }

  useEffect(() => {
    registerRenewHook(async () => verifyDeviceIdentity(await resolveDeviceIdentity()))
    const params = new URLSearchParams(location.hash.slice(1))
    const token = params.get('access_token') || ''
    const claim = params.get('claim') || ''
    if (params.has('access_token') || params.has('claim')) {
      params.delete('access_token')
      params.delete('claim')
      history.replaceState(null, '', location.pathname + location.search + (params.toString() ? '#' + params : ''))
    }
    const local = ['localhost', '127.0.0.1', '[::1]'].includes(location.hostname) && !/ChatAgentAndroid\//.test(navigator.userAgent)
    void connectDevice(true, {
      ...(local && /^[A-Za-z0-9_-]{32,256}$/.test(token) ? { token } : {}),
      ...(/^[0-9a-f]{64}$/.test(claim) ? { claim } : {}),
    })
    return stopAttempt
    // Capture the launch parameters once. User-initiated registration uses the current form.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const submitAdmin = async (event: React.FormEvent) => {
    event.preventDefault()
    const token = accessToken.trim()
    if (!token || busy) return
    stopAttempt()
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
