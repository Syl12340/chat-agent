import { useEffect, useState } from 'react'
import { chatStore, useChatStore } from '../store/chatStore.ts'
import { ConfirmActionItem } from './ConfirmActionItem.tsx'
import { WorkspaceJobs } from './WorkspaceJobs.tsx'
import { shellErrorText } from './shellErrors.ts'
import css from './Modals.module.css'

interface SandboxStatus {
  shell_available?: boolean
  workspace_jobs?: boolean
  local_agents?: { online: number; configured: number }
  limits?: { max_execution_seconds?: string; broker_execution_seconds?: string; job_capacity?: string; read_slots?: string }
  executor_state: 'not_offered' | 'worker_unavailable' | 'worker_ready' | 'local_ready' | 'unavailable'
  execution_target?: 'desktop-local' | 'server'
  file_mode?: string
  workdir?: string
  worker?: { backend: string; loopback: boolean; pty: boolean; package_proxy: boolean; persistent_home?: boolean; task_memory_bytes?: number; disk?: { total_bytes: number; free_bytes: number; free_inodes: number } }
  vm_runtime?: { active_backend?: string; instance_id?: string; instance_state?: string }
}

const INSTANCE_STATE_LABELS: Record<string, string> = {
  ready: '空闲就绪',
  busy: '正在执行',
  starting: '正在启动',
  stopping: '正在清理',
  degraded: '异常断开（需重置实例）',
  stopped: '未启动',
}

export function ContextPanel() {
  const snap = useChatStore()
  const host = snap.hostTools
  const sid = snap.currentSessionId || ''
  const [state, setState] = useState<{ session: string; status: SandboxStatus | null }>()
  const [refresh, setRefresh] = useState(0)
  const [resetMsg, setResetMsg] = useState('')
  const [resetting, setResetting] = useState(false)
  useEffect(() => {
    setResetMsg('')
    if (!sid || !snap.authenticated) return
    const controller = new AbortController()
    setState(undefined)
    void chatStore.client.json<SandboxStatus>(`/api/sessions/${encodeURIComponent(sid)}/sandbox`, { signal: controller.signal }).then(
      status => { if (!controller.signal.aborted) setState({ session: sid, status }) },
      () => { if (!controller.signal.aborted) setState({ session: sid, status: null }) },
    )
    return () => controller.abort()
  }, [sid, snap.authenticated, refresh])
  const current = state?.session === sid && snap.authenticated ? state : undefined
  const status = current?.status
  const stateLabels = {
    not_offered: '当前会话未开放', worker_unavailable: '独立 Worker 未响应',
    worker_ready: '独立 Worker 在线', local_ready: '进程沙箱可用', unavailable: '执行环境不可用',
  }
  const fixed = Boolean(host?.auto_grant || host?.env_sessions.includes(sid))
  const granted = fixed || Boolean(host?.sessions.includes(sid))

  const handleResetSandbox = async () => {
    if (!sid || resetting || snap.isStreaming) return
    const sameSession = () => chatStore.getSnapshot().currentSessionId === sid && chatStore.getSnapshot().authenticated
    setResetting(true)
    setResetMsg('')
    try {
      const next = await chatStore.resetSandbox(sid)
      if (!sameSession() || !next) return
      if (next && typeof next.executor_state === 'string') {
        setState({ session: sid, status: next as unknown as SandboxStatus })
      } else {
        setRefresh(i => i + 1)
      }
      setResetMsg('已重置执行环境，保留工作区文件和作业记录。')
    } catch (error) {
      if (sameSession()) setResetMsg(shellErrorText((error as Error).message) || '重置沙箱失败，请重试。')
    } finally {
      setResetting(false)
    }
  }

  return <div className={css.section}>
    <h3>当前会话</h3>
    <dl className={css.kvGrid}>
      <dt>角色</dt><dd>{snap.roleID || '默认角色'}</dd>
      {snap.history?.channel?.platform && <><dt>共享对话</dt><dd>{snap.history.channel.platform} · {snap.history.channel.conversation_kind === 'group' ? '群聊' : '私聊'}</dd></>}
      <dt>工作区工具</dt><dd>{host ? host.workspace_available ? '可用' : '不可用' : '尚未取得执行面状态'}</dd>
      <dt>Shell 执行端</dt><dd>{!sid ? '请先打开会话' : status ? stateLabels[status.executor_state] : current ? '暂时无法读取状态' : '正在检查…'}</dd>
      {status?.execution_target && <><dt>执行位置</dt><dd>{status.execution_target === 'desktop-local' ? '桌面本机' : '服务器'}</dd></>}
      {status?.file_mode && <><dt>工作区权限</dt><dd>{status.file_mode === 'read-only' ? '只读' : '允许工作区写入'}</dd></>}
      {status?.workdir && <><dt>工作目录</dt><dd><code>{status.workdir}</code></dd></>}
      {status?.vm_runtime?.instance_state && (
        <>
          <dt>容器实例</dt>
          <dd>{INSTANCE_STATE_LABELS[status.vm_runtime.instance_state] || status.vm_runtime.instance_state}</dd>
        </>
      )}
      {status?.local_agents && <><dt>本地执行端</dt><dd>{status.local_agents.online} / {status.local_agents.configured} 在线 · 按本机开放的动作执行</dd></>}
      {status?.limits?.max_execution_seconds && <><dt>单条命令上限</dt><dd>{status.limits.max_execution_seconds} 秒</dd></>}
      {status?.limits?.job_capacity && <><dt>命令调度</dt><dd>最多 {status.limits.job_capacity} 条含排队 · {status.limits.read_slots === '2' ? '跨会话双路只读，写入独占' : '依次执行'}</dd></>}
      {status?.limits?.broker_execution_seconds && <><dt>网页代理命令</dt><dd>独立执行，最多 {status.limits.broker_execution_seconds} 秒</dd></>}
      {status?.worker && <>
        <dt>隔离后端</dt><dd>{status.worker.backend}</dd>
        <dt>网络</dt><dd>{status.worker.package_proxy ? '获准依赖站点代理' : status.worker.loopback ? '任务内回环' : '无直接网络'}</dd>
        <dt>交互终端</dt><dd>{status.worker.pty ? '可用' : '未启用'}</dd>
        <dt>工作环境</dt><dd>{status.worker.persistent_home ? '工作区、用户目录与依赖缓存持续保留' : '工作区保留，每次启动新环境'}</dd>
        {!!status.worker.task_memory_bytes && <><dt>任务内存</dt><dd>{Math.round(status.worker.task_memory_bytes / 1024 / 1024)} MiB{status.limits?.read_slots === '2' && ' · 并行只读每路一半'}</dd></>}
        {status.worker.disk && <><dt>工作环境磁盘</dt><dd>{Math.round(status.worker.disk.free_bytes / 2 ** 20)} / {Math.round(status.worker.disk.total_bytes / 2 ** 20)} MiB 可用</dd></>}
      </>}
      <dt>宿主运维</dt><dd>{host?.configured ? granted ? fixed ? '由实例策略授权' : '当前会话已授权' : '未授权' : '未配置'}</dd>
    </dl>
    {sid && (
      <div className={css.row}>
        <button type="button" className={css.btn} onClick={() => setRefresh(i => i + 1)}>刷新执行端状态</button>
        {(status?.shell_available || status?.vm_runtime?.instance_state) && <ConfirmActionItem disabled={snap.isStreaming || resetting || ['busy', 'starting', 'stopping'].includes(status?.vm_runtime?.instance_state || '')} {...(css.btn ? { className: css.btn } : {})} onConfirm={handleResetSandbox}>重置沙箱实例</ConfirmActionItem>}
      </div>
    )}
    {resetMsg && <p className={css.status}>{resetMsg}</p>}
    {sid && (status?.workspace_jobs || status?.shell_available || status?.local_agents) && <WorkspaceJobs key={sid} session={sid} desktop={status.execution_target === 'desktop-local'} />}
    {granted && !fixed && snap.config?.device_admin && <ConfirmActionItem onConfirm={() => chatStore.toggleHostTools()}>撤销本会话运维授权</ConfirmActionItem>}
    {host?.tools.length ? <><h3>运维工具范围</h3><p className={css.hint}>{host.tools.join('、')}</p></> : null}
    <h3>上下文摘要</h3>
    <p className={css.hint}>{snap.history?.summary?.content || '当前没有压缩摘要。完整记录保留在会话中。'}</p>
  </div>
}
