import { useEffect, useState } from 'react'
import clsx from 'clsx'
import { chatStore } from '../../store/chatStore.ts'
import { useEditTransaction } from '../../store/editing.ts'
import css from '../Modals.module.css'
import { useSectionRequest, type SectionProps } from './useSectionRequest.ts'

interface MemoryItem {
  id: string
  content: string
  status: string
  revision: number
  updated_at: string
}

export function MemorySection({ roleId, focusID }: SectionProps & { focusID?: string | undefined }) {
  const [memories, setMemories] = useState<MemoryItem[]>([])
  const [memInput, setMemInput] = useState('')
  useEditTransaction(memInput.trim().length > 0)
  const { msg, setMsg, reload } = useSectionRequest(async (read, signal) => {
    const list = await read<MemoryItem[]>(`/api/memory?role_id=${encodeURIComponent(roleId)}`)
    if (signal.aborted) return
    setMemories(Array.isArray(list) ? list : [])
  }, roleId)

  const saveMemory = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!memInput.trim()) return
    try {
      await chatStore.client.json(`/api/memory?role_id=${encodeURIComponent(roleId)}`, {
        method: 'POST',
        body: JSON.stringify({ content: memInput.trim(), status: 'approved' }),
      })
      setMemInput('')
      setMsg('记忆已保存。')
      reload()
      await chatStore.refreshMemoryCount()
    } catch (err) {
      setMsg((err as Error).message || '保存失败')
    }
  }

  const approveMemory = async (item: MemoryItem) => {
    try {
      await chatStore.client.json(`/api/memory/${encodeURIComponent(item.id)}?role_id=${encodeURIComponent(roleId)}`, {
        method: 'PATCH',
        body: JSON.stringify({ status: 'approved', revision: item.revision }),
      })
      reload()
      await chatStore.refreshMemoryCount()
    } catch (err) {
      setMsg((err as Error).message || '审核失败')
    }
  }

  const deleteMemory = async (item: MemoryItem) => {
    try {
      await chatStore.client.json(
        `/api/memory/${encodeURIComponent(item.id)}?role_id=${encodeURIComponent(roleId)}&revision=${item.revision}`,
        { method: 'DELETE' },
      )
      reload()
      await chatStore.refreshMemoryCount()
    } catch (err) {
      setMsg((err as Error).message || '删除失败')
    }
  }

  useEffect(() => {
    if (!focusID || !memories.some(item => item.id === focusID)) return
    const element = document.getElementById(`memory-${focusID}`)
    element?.scrollIntoView({ block: 'center' })
    element?.focus({ preventScroll: true })
  }, [focusID, memories])

  return (
    <>
      <>
        <form onSubmit={e => void saveMemory(e)} className={css.section}>
          <label className={css.field}>
            <span>添加长期记忆</span>
            <textarea rows={2} placeholder="例如：我喜欢简洁的代码解释。" value={memInput} onChange={e => setMemInput(e.target.value)} />
          </label>
          <button type="submit" className={clsx(css.btn, css.btnPrimary)}>保存并允许用于对话</button>
        </form>
        <div className={css.section}>
          {memories.length === 0 ? (
            <p className={css.muted}>暂无记忆条目。</p>
          ) : (
            memories.map(item => (
              <div key={item.id} id={`memory-${item.id}`} tabIndex={-1} className={css.itemCard}>
                <p style={{ margin: 0 }}>{item.content}</p>
                <div className={css.row}>
                  <span className={css.muted}>{item.status === 'pending' ? '待审核' : '已审核'}</span>
                  {item.status === 'pending' && (
                    <button type="button" className={clsx(css.btn, css.btnPrimary)} onClick={() => void approveMemory(item)}>确认使用</button>
                  )}
                  <button type="button" className={clsx(css.btn, css.btnDanger)} onClick={() => void deleteMemory(item)}>删除</button>
                </div>
              </div>
            ))
          )}
        </div>
      </>
      {msg && <p className={css.status} role="status">{msg}</p>}
    </>
  )
}
