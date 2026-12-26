import { useState } from 'react'
import clsx from 'clsx'
import { chatStore } from '../../store/chatStore.ts'
import { useEditTransaction } from '../../store/editing.ts'
import css from '../Modals.module.css'
import { useSectionRequest, type SectionProps } from './useSectionRequest.ts'

interface TopicSettings {
  revision: number
  enabled: boolean
  queries: string[]
  window_start: string
  window_end: string
  visits_per_day: number
  scan_probability: number
}

interface TopicRecord {
  id: string
  revision: number
  status: string
  query?: string
  content?: string
  due_at: string
}

export function TopicsSection({ roleId }: SectionProps) {
  const [topicSettings, setTopicSettings] = useState<TopicSettings | null>(null)
  const [topicRecords, setTopicRecords] = useState<TopicRecord[]>([])
  const [topicQueriesText, setTopicQueriesText] = useState('')
  useEditTransaction(Boolean(topicQueriesText.trim()))
  const { msg, setMsg } = useSectionRequest(async (read, signal) => {
    const [settings, records] = await Promise.all([
      read<TopicSettings>(`/api/topics/settings?role_id=${encodeURIComponent(roleId)}`),
      read<TopicRecord[]>(`/api/topics?role_id=${encodeURIComponent(roleId)}`),
    ])
    if (signal.aborted) return
    setTopicSettings(settings)
    setTopicQueriesText((settings.queries || []).join('\n'))
    setTopicRecords(Array.isArray(records) ? records : [])
  }, roleId)

  const saveTopicSettings = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!topicSettings) return
    const queries = topicQueriesText
      .split('\n')
      .map(s => s.trim())
      .filter(Boolean)
      .slice(0, 5)
    try {
      const updated = await chatStore.client.json<TopicSettings>(`/api/topics/settings?role_id=${encodeURIComponent(roleId)}`, {
        method: 'PATCH',
        body: JSON.stringify({ ...topicSettings, queries }),
      })
      setTopicSettings(updated)
      setTopicQueriesText((updated.queries || []).join('\n'))
      setMsg('共同话题设置已保存。')
    } catch (err) {
      setMsg((err as Error).message || '保存话题设置失败')
    }
  }

  return (
    <>
      <>
        {topicSettings && (
          <form onSubmit={e => void saveTopicSettings(e)} className={css.section}>
            <label className={css.checkRow}>
              <input
                type="checkbox"
                checked={topicSettings.enabled}
                onChange={e => setTopicSettings({ ...topicSettings, enabled: e.target.checked })}
              />
              <span>启用共同关注话题（需服务端开启公开搜索与网页抓取）</span>
            </label>
            <label className={css.field}>
              <span>关注关键词（每行一条，最多 5 条）</span>
              <textarea
                rows={4}
                value={topicQueriesText}
                onChange={e => setTopicQueriesText(e.target.value)}
                placeholder="例如：Go 1.26 发布说明"
              />
            </label>
            <button type="submit" className={clsx(css.btn, css.btnPrimary)}>保存话题配置</button>
          </form>
        )}
        <div className={css.section}>
          {topicRecords.length === 0 ? (
            <p className={css.muted}>暂无话题追踪记录。</p>
          ) : (
            topicRecords.map(rec => (
              <div key={rec.id} className={css.itemCard}>
                <div className={css.row}>
                  <strong>{rec.query || '定时话题'}</strong>
                  <span className={css.muted}>{rec.status}</span>
                </div>
                {rec.content && <p style={{ margin: 0 }}>{rec.content}</p>}
              </div>
            ))
          )}
        </div>
      </>
      {msg && <p className={css.status} role="status">{msg}</p>}
    </>
  )
}
