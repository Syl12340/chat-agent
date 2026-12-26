import { useCallback, useEffect, useMemo, useState } from 'react'
import clsx from 'clsx'
import { chatStore, useChatStore } from '../../store/chatStore.ts'
import css from '../Modals.module.css'
import { boolOf, draftOf, etaText, type RhythmDraft, type RhythmView, type Tri } from './rhythmPanel.ts'

export type { RhythmView } from './rhythmPanel.ts'

interface CareQueueItem {
  id: string
  title: string
  status: string
  revision: number
  due_at: string
  created_at: string
  content?: string
  source_session_id?: string
}

export function CompanionRhythmPanel({ roleId }: { roleId: string }) {
  const snap = useChatStore()
  const sessions = useMemo(
    () => snap.sessions.filter(session => (session.role_id || 'companion') === roleId),
    [snap.sessions, roleId],
  )
  const [sessionId, setSessionId] = useState('')
  const [rhythm, setRhythm] = useState<RhythmView | null>(null)
  const [draft, setDraft] = useState<RhythmDraft | null>(null)
  const [queue, setQueue] = useState<CareQueueItem[]>([])
  const [msg, setMsg] = useState('')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    const first = sessions[0]
    if (first && !sessions.some(session => session.id === sessionId)) setSessionId(first.id)
  }, [sessions, sessionId])

  const loadRhythm = useCallback(async () => {
    if (!sessionId) { setRhythm(null); setDraft(null); return }
    try {
      const view = await chatStore.client.json<RhythmView>(`/api/sessions/${encodeURIComponent(sessionId)}/rhythm`)
      setRhythm(view)
      setDraft(draftOf(view))
    } catch (error) {
      setMsg((error as Error).message || '读取会话节律失败。')
    }
  }, [sessionId])

  const loadQueue = useCallback(async () => {
    try {
      const list = await chatStore.client.json<CareQueueItem[]>(`/api/care?role_id=${encodeURIComponent(roleId)}`)
      setQueue(Array.isArray(list) ? list.filter(item => item.status === 'due') : [])
    } catch {
      // The queue is optional; a missing endpoint must not break the preferences form.
    }
  }, [roleId])

  useEffect(() => { void loadRhythm() }, [loadRhythm])
  useEffect(() => { void loadQueue() }, [loadQueue])

  async function saveRhythm() {
    if (!rhythm || !draft || busy) return
    if ((draft.quiet_start.trim() === '') !== (draft.quiet_end.trim() === '')) {
      setMsg('静默时段需要同时填写开始和结束。')
      return
    }
    setBusy(true)
    try {
      const updated = await chatStore.client.json<RhythmView>(`/api/sessions/${encodeURIComponent(rhythm.session_id)}/rhythm`, {
        method: 'PUT',
        body: JSON.stringify({
          revision: rhythm.revision,
          proactive: boolOf(draft.proactive),
          quiet_start: draft.quiet_start,
          quiet_end: draft.quiet_end,
          max_bubbles: draft.max_bubbles === '' ? null : Number(draft.max_bubbles),
          stickers: boolOf(draft.stickers),
          voice: boolOf(draft.voice),
        }),
      })
      setRhythm(updated)
      setDraft(draftOf(updated))
      setMsg('会话节律已保存。')
    } catch (error) {
      setMsg((error as Error).message || '保存会话节律失败。')
      void loadRhythm()
    } finally {
      setBusy(false)
    }
  }

  async function resetRhythm() {
    if (!rhythm || busy) return
    setBusy(true)
    try {
      await chatStore.client.json(`/api/sessions/${encodeURIComponent(rhythm.session_id)}/rhythm?revision=${rhythm.revision}`, { method: 'DELETE' })
      setMsg('已恢复为继承默认节律。')
      await loadRhythm()
    } catch (error) {
      setMsg((error as Error).message || '恢复默认节律失败。')
      void loadRhythm()
    } finally {
      setBusy(false)
    }
  }

  async function careAction(item: CareQueueItem, payload: Record<string, unknown>, done: string) {
    setBusy(true)
    try {
      await chatStore.client.json(`/api/care/${encodeURIComponent(item.id)}?role_id=${encodeURIComponent(roleId)}`, {
        method: 'PATCH',
        body: JSON.stringify({ revision: item.revision, ...payload }),
      })
      setMsg(done)
      await loadQueue()
      await loadRhythm()
    } catch (error) {
      setMsg((error as Error).message || '关怀队列操作失败。')
      void loadQueue()
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className={css.section} aria-label="陪伴节律控制台">
      <h3>会话节律控制台</h3>
      {sessions.length === 0 ? (
        <p className={css.muted}>当前角色还没有会话；开始聊天后可以为每个会话单独设置节律。</p>
      ) : (
        <>
          <label className={css.field}>
            <span>会话</span>
            <select value={sessionId} onChange={event => setSessionId(event.target.value)}>
              {sessions.map(session => (
                <option key={session.id} value={session.id}>{session.title || '未命名会话'}</option>
              ))}
            </select>
          </label>
          {rhythm && draft && (
            <>
              <p className={css.muted}>
                连续未回计数：{rhythm.unanswered_count}（到 3 次后自动暂停，倍率 1x → 2x → 4x，开口恢复）
              </p>
              <label className={css.field}>
                <span>本会话主动消息</span>
                <select value={draft.proactive} onChange={event => setDraft({ ...draft, proactive: event.target.value as Tri })}>
                  <option value="">继承默认</option>
                  <option value="on">开启</option>
                  <option value="off">关闭</option>
                </select>
              </label>
              <label className={css.field}>
                <span>本会话静默时段（开始）</span>
                <input type="time" value={draft.quiet_start} onChange={event => setDraft({ ...draft, quiet_start: event.target.value })} />
              </label>
              <label className={css.field}>
                <span>本会话静默时段（结束，留空即不设）</span>
                <input type="time" value={draft.quiet_end} onChange={event => setDraft({ ...draft, quiet_end: event.target.value })} />
              </label>
              <label className={css.field}>
                <span>本会话最大气泡段数</span>
                <select value={draft.max_bubbles} onChange={event => setDraft({ ...draft, max_bubbles: event.target.value as RhythmDraft['max_bubbles'] })}>
                  <option value="">继承默认</option>
                  <option value="1">只发一条</option>
                  <option value="2">最多 2 段</option>
                  <option value="3">最多 3 段</option>
                </select>
              </label>
              <label className={css.field}>
                <span>本会话表情包</span>
                <select value={draft.stickers} onChange={event => setDraft({ ...draft, stickers: event.target.value as Tri })}>
                  <option value="">继承默认</option>
                  <option value="on">允许</option>
                  <option value="off">关闭</option>
                </select>
              </label>
              <label className={css.field}>
                <span>本会话语音</span>
                <select value={draft.voice} onChange={event => setDraft({ ...draft, voice: event.target.value as Tri })}>
                  <option value="">继承默认</option>
                  <option value="on">允许</option>
                  <option value="off">关闭</option>
                </select>
              </label>
              <div className={css.row}>
                <button type="button" className={clsx(css.btn, css.btnPrimary)} disabled={busy} onClick={() => void saveRhythm()}>保存会话节律</button>
                <button type="button" className={css.btn} disabled={busy || rhythm.revision === 0} onClick={() => void resetRhythm()}>恢复默认</button>
              </div>
            </>
          )}
        </>
      )}
      <h4>即将到来的主动关怀</h4>
      {queue.length === 0 ? (
        <p className={css.muted}>暂无到期的关怀机会。</p>
      ) : queue.map(item => (
        <div key={item.id} className={css.itemCard}>
          <p style={{ margin: 0 }}>{item.title || (item.content || '').slice(0, 40) || '主动关怀'}</p>
          <span className={css.muted}>{etaText(item.due_at)} · {new Date(item.due_at).toLocaleString('zh-CN')}</span>
          <div className={css.row}>
            <button type="button" className={css.btn} disabled={busy}
              onClick={() => void careAction(item, { defer_minutes: 60 }, '已把这条关怀延后 1 小时。')}>延后 1 小时</button>
            <button type="button" className={css.btn} disabled={busy}
              onClick={() => void careAction(item, { status: 'canceled' }, '已取消这条主动关怀。')}>取消</button>
          </div>
        </div>
      ))}
      {msg && <p className={css.status} role="status">{msg}</p>}
    </section>
  )
}
