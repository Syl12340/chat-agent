import { useEffect, useState } from 'react'
import clsx from 'clsx'
import { chatStore, useChatStore } from '../store/chatStore.ts'
import css from './Modals.module.css'

export type ThemePreference = 'auto' | 'light' | 'dark'
const THEME_STORAGE_KEY = 'chat-theme-mode'

export function readThemePreference(): ThemePreference {
  try {
    const raw = localStorage.getItem(THEME_STORAGE_KEY)
    if (raw === 'light' || raw === 'dark' || raw === 'auto') return raw
  } catch {
    // Ignore storage errors
  }
  return 'auto'
}

export function applyThemePreference(mode: ThemePreference): void {
  if (typeof document !== 'undefined') {
    document.documentElement.style.colorScheme = mode === 'auto' ? 'light dark' : mode
  }
  try {
    localStorage.setItem(THEME_STORAGE_KEY, mode)
  } catch {
    // Ignore storage errors
  }
}

interface DeviceRecord {
  id: string
  name: string
  status: string
  admin?: boolean
  created_at?: string
}

interface ModelConfigRecord {
  id: string
  label: string
  base_url: string
  model: string
  vision?: boolean
  thinking?: boolean
}

interface ChannelGateway {
  id: string
  enabled: boolean
  stats?: { mappings?: number; outbox?: { pending?: number; sending?: number; unknown?: number } }
  status?: { ready?: boolean; issues?: string[] }
}

interface ChannelIdentityRecord {
  id: string
  platform: string
  remote_user_id: string
}

interface ChannelsPayload {
  gateways?: ChannelGateway[]
  identities?: ChannelIdentityRecord[]
}

const GATEWAY_LABELS: Record<string, string> = {
  'qq-official': 'QQ 官方',
  'onebot-v11': 'OneBot',
  astrbot: 'AstrBot',
}

export function SettingsModal({ open, onClose }: { open: boolean; onClose: () => void }) {
  const snap = useChatStore()
  const [theme, setTheme] = useState<ThemePreference>(() => readThemePreference())
  const [devices, setDevices] = useState<DeviceRecord[]>([])
  const [models, setModels] = useState<ModelConfigRecord[]>([])
  const [channels, setChannels] = useState<ChannelsPayload | null>(null)
  const [linkCode, setLinkCode] = useState('')
  const [linkSourceId, setLinkSourceId] = useState('')
  const [compactMsg, setCompactMsg] = useState('整理只影响发给模型的上下文，完整聊天记录仍保留。')
  const [statusMsg, setStatusMsg] = useState('')
  const [form, setForm] = useState({
    id: '',
    label: '',
    base_url: '',
    model: '',
    api_key: '',
    vision: false,
    thinking: false,
  })

  const refreshData = async () => {
    try {
      const [devList, modelList, channelData] = await Promise.all([
        chatStore.client.json<DeviceRecord[]>('/api/devices').catch(() => []),
        chatStore.client.json<ModelConfigRecord[]>('/api/models').catch(() => []),
        snap.config?.device_admin
          ? chatStore.client.json<ChannelsPayload>('/api/channels').catch(() => null)
          : Promise.resolve(null),
      ])
      setDevices(Array.isArray(devList) ? devList : [])
      setModels(Array.isArray(modelList) ? modelList : [])
      setChannels(channelData)
    } catch {
      // Ignore permission-gated sections
    }
  }

  useEffect(() => {
    if (open && snap.authenticated) {
      void refreshData()
    }
  }, [open, snap.authenticated])

  if (!open) return null

  const updateDeviceStatus = async (id: string, status: string) => {
    try {
      await chatStore.client.json(`/api/devices/${encodeURIComponent(id)}`, {
        method: 'PATCH',
        body: JSON.stringify({ status }),
      })
      await refreshData()
    } catch (err) {
      setStatusMsg((err as Error).message || '更新设备状态失败')
    }
  }

  const submitModelConfig = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      await chatStore.client.json('/api/models', {
        method: 'POST',
        body: JSON.stringify(form),
      })
      setForm({ id: '', label: '', base_url: '', model: '', api_key: '', vision: false, thinking: false })
      setStatusMsg('模型配置已添加。')
      await refreshData()
      await chatStore.refreshOptions()
    } catch (err) {
      setStatusMsg((err as Error).message || '保存模型配置失败')
    }
  }

  const deleteModelConfig = async (id: string) => {
    try {
      await chatStore.client.json(`/api/models/${encodeURIComponent(id)}`, { method: 'DELETE' })
      await refreshData()
      await chatStore.refreshOptions()
    } catch (err) {
      setStatusMsg((err as Error).message || '删除模型配置失败')
    }
  }

  const handleCompact = async () => {
    setCompactMsg('正在整理较早的对话…')
    try {
      const res = await chatStore.compactCurrentSession()
      setCompactMsg(res.changed ? '已整理较早的对话，完整记录仍保留。' : '当前会话还很短，暂时不需要整理。')
    } catch (err) {
      setCompactMsg((err as Error).message || '整理失败')
    }
  }

  const changeTheme = (next: ThemePreference) => {
    setTheme(next)
    applyThemePreference(next)
  }

  const issueLinkCode = async () => {
    try {
      const res = await chatStore.client.json<{ code: string }>('/api/channels/link-codes', { method: 'POST' })
      setLinkCode(res.code)
      setStatusMsg(`请在 10 分钟内于目标 IM 私聊发送：绑定 ${res.code}`)
    } catch (err) {
      setStatusMsg((err as Error).message || '生成绑定码失败')
    }
  }

  const revokeChannelIdentity = async (item: ChannelIdentityRecord) => {
    const label = GATEWAY_LABELS[item.platform] || item.platform
    if (typeof confirm === 'function' && !confirm(`解绑 ${label} 的这个账号？之后需要重新使用绑定码。`)) return
    try {
      await chatStore.client.json(`/api/channels/identities/${encodeURIComponent(item.id)}`, { method: 'DELETE' })
      setStatusMsg('已解绑；未结算的私聊投递已停止。')
      await refreshData()
    } catch (err) {
      setStatusMsg((err as Error).message || '解绑 IM 身份失败')
    }
  }

  const linkCurrentToChannel = async () => {
    if (!snap.currentSessionId || !linkSourceId) return
    try {
      await chatStore.client.json(`/api/sessions/${encodeURIComponent(snap.currentSessionId)}/channel-link`, {
        method: 'POST',
        body: JSON.stringify({ channel_session_id: linkSourceId }),
      })
      setLinkSourceId('')
      setStatusMsg('后续 IM 消息会进入当前会话；旧会话记录保持不变。')
      await chatStore.refreshSessions()
      await refreshData()
    } catch (err) {
      setStatusMsg((err as Error).message || '关联渠道会话失败')
    }
  }

  const linkableChannelSessions = snap.sessions.filter(s => Boolean(s.channel) && s.id !== snap.currentSessionId)

  return (
    <div className={css.backdrop} role="dialog" aria-modal="true" aria-labelledby="spa-settings-title" onClick={e => { if (e.target === e.currentTarget) onClose() }}>
      <div className={css.modal}>
        <header className={css.modalHeader}>
          <h2 id="spa-settings-title">设置与连接</h2>
          <button type="button" className={css.closeBtn} aria-label="关闭设置" onClick={onClose}>×</button>
        </header>

        <div className={css.modalBody}>
          <section className={css.section}>
            <h3>外观主题</h3>
            <div className={css.row} role="radiogroup" aria-label="外观主题">
              {(
                [
                  ['auto', '自动跟随系统'],
                  ['light', '浅色'],
                  ['dark', '深色'],
                ] as const
              ).map(([mode, label]) => (
                <button
                  key={mode}
                  type="button"
                  role="radio"
                  aria-checked={theme === mode}
                  className={clsx(css.btn, theme === mode && css.btnPrimary)}
                  onClick={() => changeTheme(mode)}
                >
                  {label}
                </button>
              ))}
            </div>
          </section>

          <section className={css.section}>
            <h3>连接信息</h3>
            <dl className={css.kvGrid}>
              <dt>服务端版本</dt>
              <dd>{snap.config?.version || '未知'}</dd>
              <dt>当前模式</dt>
              <dd>{snap.config?.demo ? '本地演示' : snap.config?.desktop_local ? '桌面本地 Agent' : '服务端模型 API'}</dd>
              <dt>默认模型</dt>
              <dd>{snap.config?.model || '未知'}</dd>
              <dt>时区</dt>
              <dd>{snap.config?.time_zone || 'UTC'}</dd>
              <dt>网页能力</dt>
              <dd>{`${snap.config?.web_search ? '搜索已开启' : '搜索未开启'} · ${snap.config?.web_fetch ? '抓取已开启' : '抓取未开启'}`}</dd>
              <dt>图像生成</dt>
              <dd>{snap.config?.image_generation ? '已就绪' : (snap.config?.image_reason || '不可用')}</dd>
            </dl>
            <div className={css.row}>
              <button
                type="button"
                className={clsx(css.btn, css.btnDanger)}
                onClick={() => {
                  onClose()
                  chatStore.logout()
                }}
              >
                退出登录
              </button>
            </div>
          </section>

          <section className={css.section}>
            <h3>上下文整理</h3>
            <p className={css.muted}>{compactMsg}</p>
            <div className={css.row}>
              <button
                type="button"
                className={css.btn}
                disabled={!snap.currentSessionId || snap.isCompacting || snap.isStreaming}
                onClick={() => void handleCompact()}
              >
                {snap.isCompacting ? '正在整理…' : '整理较早的对话'}
              </button>
            </div>
            {snap.history?.summary?.content && (
              <details>
                <summary>查看当前上下文摘要</summary>
                <pre className={css.codeBox}>{snap.history.summary.content}</pre>
              </details>
            )}
          </section>

          {snap.config?.device_admin && (
            <>
              <section className={css.section}>
                <div className={css.row}>
                  <h3>聊天渠道与 IM 绑定</h3>
                  <button type="button" className={css.btn} onClick={() => void refreshData()}>刷新</button>
                </div>
                <p className={css.muted}>应用、QQ 与已配置的 AstrBot 平台共用同一个 Agent。私聊账号只需绑定一次，群聊不会读取私人记忆。</p>
                {(channels?.gateways || []).map(gw => {
                  const pending = (gw.stats?.outbox?.pending || 0) + (gw.stats?.outbox?.sending || 0)
                  const unknown = gw.stats?.outbox?.unknown || 0
                  return (
                    <div key={gw.id} className={css.itemCard}>
                      <div className={css.row}>
                        <strong>{GATEWAY_LABELS[gw.id] || gw.id}</strong>
                        <span className={css.muted}>
                          {gw.enabled
                            ? `已启用 · ${gw.stats?.mappings || 0} 个会话 · 待投递 ${pending} · 未确认 ${unknown}`
                            : '未启用'}
                        </span>
                      </div>
                      {gw.id === 'astrbot' && gw.status && (
                        <span className={css.muted}>
                          {gw.status.ready ? '接入检查通过' : `尚未完成接入：${(gw.status.issues || []).join('；')}`}
                        </span>
                      )}
                    </div>
                  )
                })}
                {(channels?.identities || []).length === 0 ? (
                  <p className={css.muted}>还没有绑定 IM 账号。</p>
                ) : (
                  (channels?.identities || []).map(ident => {
                    const masked = ident.remote_user_id.length > 12
                      ? `${ident.remote_user_id.slice(0, 6)}…${ident.remote_user_id.slice(-4)}`
                      : ident.remote_user_id
                    return (
                      <div key={ident.id} className={css.itemCard}>
                        <div className={css.row}>
                          <strong>{GATEWAY_LABELS[ident.platform] || ident.platform}</strong>
                          <span className={css.muted}>已绑定 · {masked}</span>
                          <button type="button" className={clsx(css.btn, css.btnDanger)} onClick={() => void revokeChannelIdentity(ident)}>
                            解绑
                          </button>
                        </div>
                      </div>
                    )
                  })
                )}
                <div className={css.row}>
                  <button type="button" className={css.btn} onClick={() => void issueLinkCode()}>
                    生成 IM 绑定码
                  </button>
                  {linkCode && <code className={css.codeBox}>{linkCode}</code>}
                </div>
                {linkableChannelSessions.length > 0 && (
                  <div className={css.row}>
                    <select
                      aria-label="选择已有 IM 会话关联到当前会话"
                      value={linkSourceId}
                      onChange={e => setLinkSourceId(e.target.value)}
                      style={{ flex: 1, minHeight: 36, borderRadius: 8, border: '1px solid var(--border-subtle)', padding: '0 10px', background: 'var(--surface-canvas)', color: 'var(--ink-primary)' }}
                    >
                      <option value="">选择一个已有 IM 会话</option>
                      {linkableChannelSessions.map(s => (
                        <option key={s.id} value={s.id}>
                          {`${s.channel?.platform === 'qq-official' ? 'QQ' : (s.channel?.platform || 'IM')} · ${s.title}`}
                        </option>
                      ))}
                    </select>
                    <button
                      type="button"
                      className={clsx(css.btn, css.btnPrimary)}
                      disabled={!snap.currentSessionId || !linkSourceId}
                      onClick={() => void linkCurrentToChannel()}
                    >
                      关联到当前会话
                    </button>
                  </div>
                )}
              </section>

              <section className={css.section}>
                <h3>设备管理</h3>
                {devices.length === 0 ? (
                  <p className={css.muted}>暂无已登记设备。</p>
                ) : (
                  devices.map(dev => (
                    <div key={dev.id} className={css.itemCard}>
                      <div className={css.row}>
                        <strong>{dev.name}</strong>
                        <span className={css.muted}>{dev.status}</span>
                        {dev.admin && <span className={css.status}>管理员</span>}
                      </div>
                      <code className={css.codeBox}>{dev.id}</code>
                      <div className={css.row}>
                        {dev.status === 'pending' && (
                          <button type="button" className={clsx(css.btn, css.btnPrimary)} onClick={() => void updateDeviceStatus(dev.id, 'approved')}>
                            批准
                          </button>
                        )}
                        {dev.status !== 'revoked' && (
                          <button type="button" className={clsx(css.btn, css.btnDanger)} onClick={() => void updateDeviceStatus(dev.id, 'revoked')}>
                            吊销
                          </button>
                        )}
                      </div>
                    </div>
                  ))
                )}
              </section>

              <section className={css.section}>
                <h3>模型服务配置</h3>
                {models.map(m => (
                  <div key={m.id} className={css.itemCard}>
                    <div className={css.row}>
                      <strong>{m.label}</strong>
                      <code className={css.muted}>{m.model}</code>
                      <button type="button" className={clsx(css.btn, css.btnDanger)} onClick={() => void deleteModelConfig(m.id)}>
                        删除
                      </button>
                    </div>
                    <span className={css.muted}>{m.base_url}</span>
                  </div>
                ))}
                <form onSubmit={e => void submitModelConfig(e)} className={css.section}>
                  <label className={css.field}>
                    <span>配置标识</span>
                    <input required pattern="[A-Za-z0-9_-]+" value={form.id} onChange={e => setForm({ ...form, id: e.target.value })} placeholder="例如 ecnu-personal" />
                  </label>
                  <label className={css.field}>
                    <span>显示名称</span>
                    <input required value={form.label} onChange={e => setForm({ ...form, label: e.target.value })} placeholder="例如 ECNU Max" />
                  </label>
                  <label className={css.field}>
                    <span>API 地址</span>
                    <input required type="url" value={form.base_url} onChange={e => setForm({ ...form, base_url: e.target.value })} placeholder="https://example.com/v1" />
                  </label>
                  <label className={css.field}>
                    <span>上游模型名</span>
                    <input required value={form.model} onChange={e => setForm({ ...form, model: e.target.value })} placeholder="deepseek-chat" />
                  </label>
                  <label className={css.field}>
                    <span>API Key</span>
                    <input type="password" value={form.api_key} onChange={e => setForm({ ...form, api_key: e.target.value })} />
                  </label>
                  <label className={css.checkRow}>
                    <input type="checkbox" checked={form.vision} onChange={e => setForm({ ...form, vision: e.target.checked })} />
                    <span>支持图片输入</span>
                  </label>
                  <label className={css.checkRow}>
                    <input type="checkbox" checked={form.thinking} onChange={e => setForm({ ...form, thinking: e.target.checked })} />
                    <span>支持思考强度</span>
                  </label>
                  <button type="submit" className={clsx(css.btn, css.btnPrimary)}>添加模型配置</button>
                </form>
              </section>
            </>
          )}

          {statusMsg && <p className={css.status}>{statusMsg}</p>}
        </div>
      </div>
    </div>
  )
}
