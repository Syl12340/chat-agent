import { useEffect, useState } from 'react'
import clsx from 'clsx'
import { chatStore, useChatStore } from '../store/chatStore.ts'
import css from './Modals.module.css'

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

export function SettingsModal({ open, onClose }: { open: boolean; onClose: () => void }) {
  const snap = useChatStore()
  const [devices, setDevices] = useState<DeviceRecord[]>([])
  const [models, setModels] = useState<ModelConfigRecord[]>([])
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
      const [devList, modelList] = await Promise.all([
        chatStore.client.json<DeviceRecord[]>('/api/devices').catch(() => []),
        chatStore.client.json<ModelConfigRecord[]>('/api/models').catch(() => []),
      ])
      setDevices(Array.isArray(devList) ? devList : [])
      setModels(Array.isArray(modelList) ? modelList : [])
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

  return (
    <div className={css.backdrop} role="dialog" aria-modal="true" aria-labelledby="spa-settings-title" onClick={e => { if (e.target === e.currentTarget) onClose() }}>
      <div className={css.modal}>
        <header className={css.modalHeader}>
          <h2 id="spa-settings-title">设置与连接</h2>
          <button type="button" className={css.closeBtn} aria-label="关闭设置" onClick={onClose}>×</button>
        </header>

        <div className={css.modalBody}>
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
