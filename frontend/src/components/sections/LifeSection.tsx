import { useState } from 'react'
import clsx from 'clsx'
import { chatStore } from '../../store/chatStore.ts'
import { useEditTransaction } from '../../store/editing.ts'
import css from '../Modals.module.css'
import { useSectionRequest, type SectionProps } from './useSectionRequest.ts'

interface EpisodeItem {
  id: string
  title: string
  content: string
  status: string
  revision: number
  created_at: string
}

export function LifeSection({ roleId }: SectionProps) {
  const [episodes, setEpisodes] = useState<EpisodeItem[]>([])
  const [episodeTitle, setEpisodeTitle] = useState('')
  const [episodeContent, setEpisodeContent] = useState('')
  useEditTransaction(Boolean(episodeTitle.trim() || episodeContent.trim()))
  const { msg, setMsg, reload } = useSectionRequest(async (read, signal) => {
    const list = await read<EpisodeItem[]>(`/api/episodes?role_id=${encodeURIComponent(roleId)}`)
    if (signal.aborted) return
    setEpisodes(Array.isArray(list) ? list : [])
  }, roleId)

  const addEpisode = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!episodeTitle.trim() || !episodeContent.trim()) return
    try {
      await chatStore.client.json(`/api/episodes?role_id=${encodeURIComponent(roleId)}`, {
        method: 'POST',
        body: JSON.stringify({
          title: episodeTitle.trim(),
          content: episodeContent.trim(),
          status: 'open',
          allow_followup: false,
        }),
      })
      setEpisodeTitle('')
      setEpisodeContent('')
      setMsg('生活事件已记录。')
      reload()
    } catch (err) {
      setMsg((err as Error).message || '保存事件失败')
    }
  }

  return (
    <>
      <>
        <form onSubmit={e => void addEpisode(e)} className={css.section}>
          <label className={css.field}>
            <span>事件标题</span>
            <input value={episodeTitle} onChange={e => setEpisodeTitle(e.target.value)} placeholder="例如：周五有个汇报" />
          </label>
          <label className={css.field}>
            <span>事件详情</span>
            <textarea rows={2} value={episodeContent} onChange={e => setEpisodeContent(e.target.value)} placeholder="简要说明背景或后续关注点" />
          </label>
          <button type="submit" className={clsx(css.btn, css.btnPrimary)}>记录生活事件</button>
        </form>
        <div className={css.section}>
          {episodes.length === 0 ? (
            <p className={css.muted}>暂无生活事件记录。</p>
          ) : (
            episodes.map(ep => (
              <div key={ep.id} className={css.itemCard}>
                <div className={css.row}>
                  <strong>{ep.title}</strong>
                  <span className={css.muted}>{ep.status}</span>
                </div>
                <p style={{ margin: 0 }}>{ep.content}</p>
              </div>
            ))
          )}
        </div>
      </>
      {msg && <p className={css.status} role="status">{msg}</p>}
    </>
  )
}
