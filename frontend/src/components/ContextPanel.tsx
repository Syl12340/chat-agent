import { chatStore, useChatStore } from '../store/chatStore.ts'
import { ConfirmActionItem } from './ConfirmActionItem.tsx'
import css from './Modals.module.css'

export function ContextPanel() {
  const snap = useChatStore()
  const host = snap.hostTools
  const sid = snap.currentSessionId || ''
  const fixed = Boolean(host?.auto_grant || host?.env_sessions.includes(sid))
  const granted = fixed || Boolean(host?.sessions.includes(sid))
  return <div className={css.section}>
    <h3>当前会话</h3>
    <dl className={css.kvGrid}>
      <dt>角色</dt><dd>{snap.roleID || '默认角色'}</dd>
      <dt>工作区工具</dt><dd>{host ? host.workspace_available ? '可用' : '不可用' : '尚未取得执行面状态'}</dd>
      <dt>Shell 工具</dt><dd>{host ? host.shell_available ? '可用' : '不可用' : '未知'}</dd>
      <dt>宿主运维</dt><dd>{host?.configured ? granted ? fixed ? '由实例策略授权' : '当前会话已授权' : '未授权' : '未配置'}</dd>
    </dl>
    {granted && !fixed && snap.config?.device_admin && <ConfirmActionItem onConfirm={() => chatStore.toggleHostTools()}>撤销本会话运维授权</ConfirmActionItem>}
    {host?.tools.length ? <><h3>运维工具范围</h3><p className={css.hint}>{host.tools.join('、')}</p></> : null}
    <h3>上下文摘要</h3>
    <p className={css.hint}>{snap.history?.summary?.content || '当前没有压缩摘要。完整记录保留在会话中。'}</p>
    <p className={css.hint}>工具可用状态不代表独立 Worker 正在运行。快照、资源配额与逐条召回记忆尚无可用查询接口。</p>
  </div>
}
