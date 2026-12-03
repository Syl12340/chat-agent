import { useState } from 'react'
import clsx from 'clsx'
import { chatStore } from '../../store/chatStore.ts'
import css from '../Modals.module.css'
import { useSectionRequest } from './useSectionRequest.ts'

interface LocalAgentDevice {
  device_id: string
  online: boolean
  capabilities?: string[]
  actions?: string[]
  last_seen?: string
}

interface LocalAgentOperation {
  operation_id: string
  kind: string
  status: string
  device_id: string
  target?: string
  output?: string
  error?: string
}

export function SandboxDevicesSection() {
  const [localDevices, setLocalDevices] = useState<LocalAgentDevice[]>([])
  const [localOperations, setLocalOperations] = useState<LocalAgentOperation[]>([])
  const { msg, setMsg, reload } = useSectionRequest(async (read, signal) => {
    const status = await read<{
      devices?: LocalAgentDevice[]
      operations?: LocalAgentOperation[]
    }>('/api/local-agent/status')
    if (signal.aborted) return
    setLocalDevices(Array.isArray(status?.devices) ? status.devices : [])
    setLocalOperations(Array.isArray(status?.operations) ? status.operations : [])
  })

  const cancelLocalOperation = async (operationId: string) => {
    try {
      await chatStore.client.json(`/api/local-agent/operations/${encodeURIComponent(operationId)}/cancel`, {
        method: 'POST',
      })
      reload()
    } catch (err) {
      setMsg((err as Error).message || '取消任务失败')
    }
  }

  return (
    <>
      <div className={css.section}>
        <h3>执行设备</h3>
        {localDevices.length === 0 ? (
          <p className={css.muted}>没有已连接的远程执行端（桌面本地版直接使用内置工作区）。</p>
        ) : (
          localDevices.map(dev => (
            <div key={dev.device_id} className={css.itemCard}>
              <strong>{dev.device_id}</strong>
              <span className={css.muted}>
                {dev.online ? '在线' : '离线'}
                {dev.capabilities?.length ? ` · ${dev.capabilities.join(' / ')}` : ''}
              </span>
            </div>
          ))
        )}
        <h3>本机任务</h3>
        {localOperations.length === 0 ? (
          <p className={css.muted}>暂无本机代理任务记录。</p>
        ) : (
          localOperations.map(op => (
            <div key={op.operation_id} className={css.itemCard}>
              <div className={css.row}>
                <strong>{`${op.kind} · ${op.target || op.operation_id}`}</strong>
                <span className={css.muted}>{op.status}</span>
              </div>
              {op.error && <p className={css.status}>{op.error}</p>}
              {(op.status === 'queued' || op.status === 'running') && (
                <button type="button" className={clsx(css.btn, css.btnDanger)} onClick={() => void cancelLocalOperation(op.operation_id)}>
                  请求取消
                </button>
              )}
            </div>
          ))
        )}
      </div>
      {msg && <p className={css.status} role="status">{msg}</p>}
    </>
  )
}
