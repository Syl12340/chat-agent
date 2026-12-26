import { useState } from 'react'
import clsx from 'clsx'
import { chatStore } from '../../store/chatStore.ts'
import css from '../Modals.module.css'
import { useSectionRequest, type SectionProps } from './useSectionRequest.ts'
import { CompanionRhythmPanel } from './CompanionRhythmPanel.tsx'

interface CompanionPrefs {
  preferred_name: string
  reply_length: string
  reply_rhythm: string
  tone: string
  advice: string
  questions: string
}

interface CompanionSnapshot {
  revision: number
  preferences: CompanionPrefs
}

export function CompanionSection({ roleId }: SectionProps) {
  const [companionSnap, setCompanionSnap] = useState<CompanionSnapshot | null>(null)
  const [companionForm, setCompanionForm] = useState<CompanionPrefs>({
    preferred_name: '',
    reply_length: 'default',
    reply_rhythm: 'default',
    tone: 'default',
    advice: 'default',
    questions: 'default',
  })
  const { msg, setMsg } = useSectionRequest(async (read, signal) => {
    const data = await read<CompanionSnapshot>(`/api/roles/${encodeURIComponent(roleId)}/companion`)
    if (signal.aborted) return
    setCompanionSnap(data)
    setCompanionForm(data.preferences)
  }, roleId)

  const saveCompanion = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!companionSnap) return
    try {
      const updated = await chatStore.client.json<CompanionSnapshot>(
        `/api/roles/${encodeURIComponent(roleId)}/companion`,
        {
          method: 'PATCH',
          body: JSON.stringify({ revision: companionSnap.revision, ...companionForm }),
        },
      )
      setCompanionSnap(updated)
      setCompanionForm(updated.preferences)
      setMsg('陪伴偏好已更新。')
    } catch (err) {
      setMsg((err as Error).message || '保存陪伴偏好失败')
    }
  }

  return (
    <>
      <form onSubmit={e => void saveCompanion(e)} className={css.section}>
        <label className={css.field}>
          <span>如何称呼你</span>
          <input
            maxLength={40}
            value={companionForm.preferred_name}
            onChange={e => setCompanionForm({ ...companionForm, preferred_name: e.target.value })}
            placeholder="留空则自然交流"
          />
        </label>
        <label className={css.field}>
          <span>回复篇幅</span>
          <select value={companionForm.reply_length} onChange={e => setCompanionForm({ ...companionForm, reply_length: e.target.value })}>
            <option value="default">默认</option>
            <option value="short">简短</option>
            <option value="detailed">细致</option>
          </select>
        </label>
        <label className={css.field}>
          <span>回复节奏</span>
          <select value={companionForm.reply_rhythm} onChange={e => setCompanionForm({ ...companionForm, reply_rhythm: e.target.value })}>
            <option value="default">默认</option>
            <option value="single">单条完整</option>
            <option value="bubbles">自然分段</option>
          </select>
        </label>
        <label className={css.field}>
          <span>语气风格</span>
          <select value={companionForm.tone} onChange={e => setCompanionForm({ ...companionForm, tone: e.target.value })}>
            <option value="default">默认</option>
            <option value="natural">自然克制</option>
            <option value="warm">温和关切</option>
            <option value="playful">轻松活泼</option>
          </select>
        </label>
        <label className={css.field}>
          <span>建议方式</span>
          <select value={companionForm.advice} onChange={e => setCompanionForm({ ...companionForm, advice: e.target.value })}>
            <option value="default">默认</option>
            <option value="ask_first">先倾听再问是否需要建议</option>
            <option value="on_request">仅在请求时给出建议</option>
          </select>
        </label>
        <label className={css.field}>
          <span>提问频率</span>
          <select value={companionForm.questions} onChange={e => setCompanionForm({ ...companionForm, questions: e.target.value })}>
            <option value="default">默认</option>
            <option value="light">少反问</option>
            <option value="normal">自然互动</option>
          </select>
        </label>
        <button type="submit" className={clsx(css.btn, css.btnPrimary)} disabled={!companionSnap}>保存陪伴偏好</button>
      </form>
      {msg && <p className={css.status} role="status">{msg}</p>}
      <CompanionRhythmPanel roleId={roleId} />
    </>
  )
}
