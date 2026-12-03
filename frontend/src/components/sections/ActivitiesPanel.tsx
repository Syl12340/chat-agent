import { useState } from 'react'
import clsx from 'clsx'
import { chatStore, useChatStore } from '../../store/chatStore.ts'
import css from '../Modals.module.css'
import { useSectionRequest, type SectionProps } from './useSectionRequest.ts'

interface ActivityItem {
  id: string
  kind: string
  title: string
  goal: string
  progress: string
  status: string
  revision: number
}

export function ActivitiesPanel({ roleId }: SectionProps) {
  const snap = useChatStore()
  const [activities, setActivities] = useState<ActivityItem[]>([])
  const [activityTitle, setActivityTitle] = useState('')
  const [activityKind, setActivityKind] = useState('reading')
  const { msg, setMsg, reload } = useSectionRequest(async (read, signal) => {
    const list = await read<ActivityItem[]>(`/api/activities?role_id=${encodeURIComponent(roleId)}`)
    if (signal.aborted) return
    setActivities(Array.isArray(list) ? list : [])
  }, roleId)

  const addActivity = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!activityTitle.trim()) return
    try {
      await chatStore.client.json(`/api/activities?role_id=${encodeURIComponent(roleId)}`, {
        method: 'POST',
        body: JSON.stringify({
          kind: activityKind,
          title: activityTitle.trim(),
          goal: '',
          progress: '刚刚创建',
          idempotency_key: `act-${Date.now()}`,
        }),
      })
      setActivityTitle('')
      setMsg('共同活动已保存。')
      reload()
    } catch (err) {
      setMsg((err as Error).message || '保存共同活动失败')
    }
  }

  const attachActivityToSession = async (activityId: string) => {
    if (!snap.currentSessionId) return
    try {
      await chatStore.client.json(`/api/activities/${encodeURIComponent(activityId)}/attach?role_id=${encodeURIComponent(roleId)}`, {
        method: 'POST',
        body: JSON.stringify({ session_id: snap.currentSessionId }),
      })
      setMsg('已关联到当前会话。')
      await chatStore.refreshHistory()
    } catch (err) {
      setMsg((err as Error).message || '关联失败')
    }
  }

  return (
    <>
      <>
        <form onSubmit={e => void addActivity(e)} className={css.section}>
          <div className={css.row}>
            <select value={activityKind} onChange={e => setActivityKind(e.target.value)} style={{ minHeight: 36, borderRadius: 8, border: '1px solid var(--border-subtle)', padding: '0 8px', background: 'var(--surface-canvas)' }}>
              <option value="reading">共读</option>
              <option value="learning">学习</option>
              <option value="watch">追剧/观影</option>
              <option value="project">小项目</option>
            </select>
            <input
              style={{ flex: 1, minHeight: 36, padding: '6px 10px', borderRadius: 8, border: '1px solid var(--border-subtle)', background: 'var(--surface-canvas)' }}
              placeholder="添加一起推进的项目/书目…"
              value={activityTitle}
              onChange={e => setActivityTitle(e.target.value)}
            />
            <button type="submit" className={clsx(css.btn, css.btnPrimary)}>新建</button>
          </div>
        </form>
        <div className={css.section}>
          {activities.length === 0 ? (
            <p className={css.muted}>暂无共同活动记录。</p>
          ) : (
            activities.map(item => (
              <div key={item.id} className={css.itemCard}>
                <div className={css.row}>
                  <strong>{item.title}</strong>
                  <span className={css.muted}>{item.status}</span>
                </div>
                {item.progress && <p className={css.muted}>{item.progress}</p>}
                <button
                  type="button"
                  className={css.btn}
                  disabled={!snap.currentSessionId}
                  onClick={() => void attachActivityToSession(item.id)}
                >
                  关联到当前会话
                </button>
              </div>
            ))
          )}
        </div>
      </>
      {msg && <p className={css.status} role="status">{msg}</p>}
    </>
  )
}
