import { useEffect, useState } from 'react'
import clsx from 'clsx'
import { chatStore, useChatStore } from '../store/chatStore.ts'
import { useEditTransaction } from '../store/editing.ts'
import css from './Modals.module.css'
import { ConfirmActionItem } from './ConfirmActionItem.tsx'
import { MenuIcon } from './MenuIcon.tsx'
import { useModalFocus } from '../hooks/useModalFocus.ts'
import { RoleDetailDrilldown } from './sections/RoleDetailDrilldown.tsx'
import { RoleProposalsSection } from './sections/RoleProposalsSection.tsx'
import { MemorySection } from './sections/MemorySection.tsx'
import { LifeSection } from './sections/LifeSection.tsx'
import { CompanionSection } from './sections/CompanionSection.tsx'
import { TopicsSection } from './sections/TopicsSection.tsx'
import { SandboxDevicesSection } from './sections/SandboxDevicesSection.tsx'
import { ModelUsageSection } from './sections/ModelUsageSection.tsx'
import { registerDeviceIdentity, resolveDeviceIdentity, verifyDeviceIdentity, type DeviceRecord } from '../store/deviceAuth.ts'

const GROUPS = [
  ['general', '通用与外观'], ['roles', '角色与人设'], ['memory', '长期记忆'],
  ['sandbox', '执行与沙箱'], ['channels', 'IM 频道与仿生'], ['models', '模型与用量'],
] as const
type SettingsGroup = typeof GROUPS[number][0]
const PAGES = {
  roles: [['role', '编辑角色文档'], ['proposals', '审核设定提案'], ['life', '生活事件']],
  memory: [['memory', '查看与编辑记忆'], ['topics', '共同话题']],
  sandbox: [['devices', '执行设备与本机作业']],
  channels: [['companion', '陪伴偏好']],
  models: [['usage', '对话模型用量']],
} as const
type SettingsPage = (typeof PAGES)[keyof typeof PAGES][number][0]
const pageIcons = {
  role: 'compose', proposals: 'tasks', life: 'activities', memory: 'memory',
  topics: 'channels', devices: 'devices', companion: 'care', usage: 'models',
} as const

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

interface ModelConfigRecord {
  id: string
  label: string
  base_url: string
  model: string
  vision?: boolean
  thinking?: boolean
}

interface ChannelGateway {
  issue?: string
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

export function SettingsModal({ open, onClose, memoryTarget }: {
  open: boolean; onClose: () => void; memoryTarget?: { id: string; role_id: string } | undefined
}) {
  const [closeWarning, setCloseWarning] = useState(false)
  const requestClose = () => {
    if (modalRef.current?.querySelector('[data-unsaved="true"]')) { setCloseWarning(true); return }
    onClose()
  }
  const modalRef = useModalFocus(open, () => {
    if (page) { backFromPage(); return }
    if (detailOpen && matchMedia('(max-width: 767px)').matches) { setDetailOpen(false); focusGroup(); return }
    requestClose()
  })
  const [group, setGroup] = useState<SettingsGroup>('general')
  const [detailOpen, setDetailOpen] = useState(false)
  const [page, setPage] = useState<SettingsPage | null>(null)
  const [roleDrafts, setRoleDrafts] = useState<Record<string, string>>({})
  useEditTransaction(Object.keys(roleDrafts).length > 0)
  const snap = useChatStore()
  const roleId = snap.roleID || 'companion'
  useEffect(() => {
    if (!open || !memoryTarget) return
    setGroup('memory')
    setDetailOpen(true)
    setPage('memory')
  }, [open, memoryTarget])
  const focusDetail = () => requestAnimationFrame(() => {
    const detail = modalRef.current?.querySelector<HTMLElement>('[data-settings-detail]')
    if (!detail) return
    detail.scrollTop = 0
    detail.focus()
  })
  const focusGroup = () => requestAnimationFrame(() => modalRef.current?.querySelector<HTMLElement>('[aria-current="page"]')?.focus())
  const backFromPage = () => {
    const target = page
    setPage(null)
    requestAnimationFrame(() => modalRef.current?.querySelector<HTMLElement>(`[data-settings-page="${target}"]`)?.focus())
  }
  const [theme, setTheme] = useState<ThemePreference>(() => readThemePreference())
  const [devices, setDevices] = useState<DeviceRecord[]>([])
  const [deviceError, setDeviceError] = useState('')
  const [deviceBusy, setDeviceBusy] = useState(false)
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
        snap.config?.device_admin
          ? chatStore.client.json<{ devices: DeviceRecord[] }>('/api/devices').then(payload => {
            setDeviceError('')
            return payload.devices
          }).catch((error: Error) => {
            setDeviceError(error.message || '暂时无法读取信任设备')
            return null
          })
          : Promise.resolve(null),
        chatStore.client.json<ModelConfigRecord[]>('/api/models').catch(() => []),
        snap.config?.device_admin
          ? chatStore.client.json<ChannelsPayload>('/api/channels').catch(() => null)
          : Promise.resolve(null),
      ])
      if (Array.isArray(devList)) setDevices(devList)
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

  const updateDeviceStatus = async (device: DeviceRecord, status: 'approved' | 'revoked') => {
    setDeviceBusy(true)
    setStatusMsg('')
    try {
      await chatStore.client.json(`/api/devices/${encodeURIComponent(device.id)}`, {
        method: 'PATCH',
        body: JSON.stringify({ status, revision: device.revision }),
      })
      setStatusMsg(status === 'approved' ? '设备已获信任。' : '设备信任已撤销。')
      await refreshData()
    } catch (err) {
      setStatusMsg((err as Error).message || '更新设备状态失败')
      await refreshData()
    } finally {
      setDeviceBusy(false)
    }
  }

  const trustCurrentDevice = async () => {
    setDeviceBusy(true)
    setStatusMsg('')
    try {
      const identity = await resolveDeviceIdentity()
      const record = await registerDeviceIdentity(identity)
      if (record.status === 'revoked') throw new Error('此设备的信任已撤销。请先在信任设备列表中恢复授权。')
      if (record.status === 'pending') {
        await chatStore.client.json(`/api/devices/${encodeURIComponent(record.id)}`, {
          method: 'PATCH', body: JSON.stringify({ status: 'approved', revision: record.revision }),
        })
      }
      const token = await verifyDeviceIdentity(identity)
      await chatStore.connect(token, 'device')
      await refreshData()
      setStatusMsg('此设备已切换到签名登录，下次打开会自动验证。')
    } catch (error) {
      setStatusMsg((error as Error).message || '信任此设备失败')
    } finally {
      setDeviceBusy(false)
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
    <div ref={modalRef} tabIndex={-1} className={css.backdrop} role="dialog" aria-modal="true" aria-labelledby="spa-settings-title" onClick={e => { if (e.target === e.currentTarget) requestClose() }}>
      <div className={clsx(css.modal, css.settingsModal)} data-unsaved={Object.keys(roleDrafts).length ? 'true' : undefined}>
        <header className={css.modalHeader}>
          <h2 id="spa-settings-title">设置</h2>
          <button type="button" className={css.closeBtn} aria-label="关闭设置" onClick={requestClose}>×</button>
        </header>

        {closeWarning && <div className={css.closeWarning} role="alert">
          <span>有尚未保存的修改。</span>
          <button type="button" className={css.btn} onClick={() => { setCloseWarning(false); modalRef.current?.querySelector<HTMLElement>('[data-settings-detail]')?.focus() }}>继续编辑</button>
          <ConfirmActionItem className={clsx(css.btn)} onConfirm={() => { setCloseWarning(false); setRoleDrafts({}); setForm({id:"",label:"",base_url:"",model:"",api_key:"",vision:false,thinking:false}); onClose() }}>放弃修改并关闭</ConfirmActionItem>
        </div>}
        <div className={clsx(css.settingsLayout, detailOpen && css.settingsDetailOpen)}>
          <nav className={css.settingsNav} aria-label="设置分组">
            {GROUPS.map(([id, label]) => <button key={id} type="button"
              aria-current={group === id ? 'page' : undefined}
              onClick={() => { setGroup(id); setPage(null); setDetailOpen(true); setStatusMsg(''); focusDetail() }}>
              <MenuIcon name={id} />{label}<MenuIcon name="next" size={16} />
            </button>)}
          </nav>
        <div data-settings-detail tabIndex={-1} className={clsx(css.modalBody, css.settingsDetail)}>
          {page ? <>
            <button type="button" className={css.sectionBack} onClick={backFromPage}>← {GROUPS.find(([id]) => id === group)?.[1]}</button>
            <section key={`${roleId}:${page}`} className={css.section} aria-label="设置详情">
              {page === 'role' && <RoleDetailDrilldown roleId={roleId} roleDrafts={roleDrafts} setRoleDrafts={setRoleDrafts} />}
              {page === 'proposals' && <RoleProposalsSection roleId={roleId} />}
              {page === 'life' && <LifeSection roleId={roleId} />}
              {page === 'memory' && <MemorySection roleId={memoryTarget?.role_id || roleId} focusID={memoryTarget?.id} />}
              {page === 'topics' && <TopicsSection roleId={roleId} />}
              {page === 'devices' && <SandboxDevicesSection />}
              {page === 'companion' && <CompanionSection roleId={roleId} />}
              {page === 'usage' && <ModelUsageSection />}
            </section>
          </> : <>
          <button type="button" className={css.settingsBack} onClick={() => { setDetailOpen(false); focusGroup() }}>← 设置</button>
          {group in PAGES && <div className={css.settingsPages}>
            {PAGES[group as keyof typeof PAGES].map(([id, label]) => (
              <button key={id} type="button" data-settings-page={id} onClick={() => { setPage(id); focusDetail() }}>
                <MenuIcon name={pageIcons[id]} /><span>{label}</span><MenuIcon name="next" size={16} />
              </button>
            ))}
          </div>}
          <section hidden={group !== 'general'} className={css.section}>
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

          <section hidden={group !== 'general'} className={css.section}>
            <h3>连接信息</h3>
            {/ChatAgentAndroid\//.test(navigator.userAgent) && <div className={css.row}>
              {([['refresh','刷新页面'],['checkUpdate','检查 App 更新'],['openServer','服务器连接']] as const).map(([action,label]) => <button key={action} type="button" className={css.btn} onClick={() => {
                const shell = (window as unknown as {ChatAndroidShell?: Record<string,()=>Promise<unknown>>}).ChatAndroidShell
                if (!shell?.[action]) { setStatusMsg('客户端连接尚未就绪。'); return }
                void shell[action]().catch(error=>setStatusMsg(error.message || '操作失败'))
              }}>{label}</button>)}
            </div>}
            <p className={css.hint}>客户端版本：{/ChatAgentAndroid\/([^\s]+)/.exec(navigator.userAgent)?.[1] || '网页版'}</p>
            <dl className={css.kvGrid}>
              <dt>服务端版本</dt>
              <dd>{snap.config?.version || '未知'}</dd>
              <dt>当前模式</dt>
              <dd>{snap.config?.demo ? '本地演示' : snap.config?.desktop_local ? '桌面本地 Agent' : '服务端模型 API'}</dd>
              <dt>登录方式</dt>
              <dd>{snap.config?.auth_method === 'device' ? '已信任设备 · 签名验证' : '管理员口令'}</dd>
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

          <section hidden={group !== 'models'} className={css.section}>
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
              <section hidden={group !== 'channels'} className={css.section}>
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
                          {gw.issue || (gw.enabled
                            ? `已启用 · ${gw.stats?.mappings || 0} 个会话 · 待投递 ${pending} · 未确认 ${unknown}`
                            : '未启用')}
                        </span>
                      </div>
                      {!gw.issue && gw.id === 'astrbot' && gw.status && (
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
                          <ConfirmActionItem className={clsx(css.btn, css.btnDanger)} onConfirm={() => revokeChannelIdentity(ident)}>
                            解绑
                          </ConfirmActionItem>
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

              <section hidden={group !== 'general'} className={css.section}>
                <h3>信任设备</h3>
                <div className={css.row}>
                  {snap.config?.auth_method === 'owner' && (
                    <ConfirmActionItem className={clsx(css.btn, css.btnPrimary)} disabled={deviceBusy} onConfirm={trustCurrentDevice}>信任此设备</ConfirmActionItem>
                  )}
                  <button type="button" className={css.btn} disabled={deviceBusy} onClick={() => void refreshData()}>刷新设备</button>
                </div>
                {deviceError && <p className={css.error} role="alert">{deviceError}</p>}
                {!deviceError && devices.length === 0 ? (
                  <p className={css.muted}>暂无已登记设备。</p>
                ) : (
                  devices.map(dev => (
                    <div key={dev.id} className={css.itemCard}>
                      <div className={css.row}>
                        <strong>{dev.name}</strong>
                        <span className={css.muted}>{dev.status === 'approved' ? '已信任' : dev.status === 'pending' ? '待批准' : '已撤销'}</span>
                        {snap.config?.device_id === dev.id && <span className={css.status}>此设备</span>}
                      </div>
                      <code className={css.codeBox}>{dev.id}</code>
                      <div className={css.row}>
                        {dev.status !== 'approved' && (
                          <button type="button" disabled={deviceBusy} className={clsx(css.btn, css.btnPrimary)} onClick={() => void updateDeviceStatus(dev, 'approved')}>
                            {dev.status === 'pending' ? '批准' : '恢复授权'}
                          </button>
                        )}
                        {dev.status !== 'revoked' && (
                          <ConfirmActionItem className={clsx(css.btn, css.btnDanger)} disabled={deviceBusy} onConfirm={() => updateDeviceStatus(dev, 'revoked')}>
                            吊销
                          </ConfirmActionItem>
                        )}
                      </div>
                    </div>
                  ))
                )}
              </section>

              <section hidden={group !== 'models'} className={css.section}>
                <h3>模型服务配置</h3>
                {models.map(m => (
                  <div key={m.id} className={css.itemCard}>
                    <div className={css.row}>
                      <strong>{m.label}</strong>
                      <code className={css.muted}>{m.model}</code>
                      <ConfirmActionItem className={clsx(css.btn, css.btnDanger)} onConfirm={() => deleteModelConfig(m.id)}>
                        删除
                      </ConfirmActionItem>
                    </div>
                    <span className={css.muted}>{m.base_url}</span>
                  </div>
                ))}
                <form data-unsaved={Object.values(form).some(Boolean) ? "true" : undefined} onSubmit={e => void submitModelConfig(e)} className={css.section}>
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
                  <div className={css.saveBar}>
                    {Object.values(form).some(Boolean) && <><span>有未保存更改</span><button type="button" className={css.btn} onClick={() => setForm({id:'',label:'',base_url:'',model:'',api_key:'',vision:false,thinking:false})}>重置</button></>}
                    <button type="submit" className={clsx(css.btn, css.btnPrimary)}>保存配置</button>
                  </div>
                </form>
              </section>
            </>
          )}

          {statusMsg && <p className={css.status}>{statusMsg}</p>}
          </>}
        </div>
        </div>
      </div>
    </div>
  )
}
