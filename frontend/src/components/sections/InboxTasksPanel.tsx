import { useState } from 'react'
import clsx from 'clsx'
import { chatStore } from '../../store/chatStore.ts'
import css from '../Modals.module.css'
import { useSectionRequest, type SectionProps } from './useSectionRequest.ts'

interface TaskItem {
  id: string
  title: string
  status: string
  revision: number
  due_at?: string
}

export function InboxTasksPanel({ roleId }: SectionProps) {
  const [todos, setTodos] = useState<TaskItem[]>([])
  const [reminders, setReminders] = useState<TaskItem[]>([])
  const [todoInput, setTodoInput] = useState('')
  const [updating, setUpdating] = useState(false)
  const { msg, setMsg, reload } = useSectionRequest(async (read, signal) => {
    const [list, reminders] = await Promise.all([
      read<TaskItem[]>(`/api/todos?role_id=${encodeURIComponent(roleId)}`),
      read<TaskItem[]>(`/api/reminders?role_id=${encodeURIComponent(roleId)}`),
    ])
    if (signal.aborted) return
    setTodos(Array.isArray(list) ? list : [])
    setReminders(reminders.filter(item => item.status === 'scheduled' || item.status === 'due'))
  }, roleId)

  const addTodo = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!todoInput.trim()) return
    try {
      await chatStore.client.json(`/api/todos?role_id=${encodeURIComponent(roleId)}`, {
        method: 'POST',
        body: JSON.stringify({ title: todoInput.trim() }),
      })
      setTodoInput('')
      reload()
    } catch (err) {
      setMsg((err as Error).message || '添加待办失败')
    }
  }

  const toggleTodo = async (item: TaskItem) => {
    setUpdating(true)
    try {
      const query = new URLSearchParams({ role_id: roleId })
      const status = item.status === 'done' ? 'open' : 'done'
      const updated = await chatStore.client.json<TaskItem>(`/api/todos/${encodeURIComponent(item.id)}?${query}`, {
        method: 'PATCH', body: JSON.stringify({ status, revision: item.revision }),
      })
      setTodos(current => current.map(todo => todo.id === item.id ? updated : todo))
    } catch (error) {
      setMsg((error as Error).message || '待办更新失败')
      reload()
    } finally {
      setUpdating(false)
    }
  }

  return (
    <>
      <>
        <form onSubmit={e => void addTodo(e)} className={css.row}>
          <input
            style={{ flex: 1, minHeight: 36, padding: '6px 10px', borderRadius: 8, border: '1px solid var(--border-subtle)', background: 'var(--surface-canvas)' }}
            placeholder="添加一件待办…"
            value={todoInput}
            onChange={e => setTodoInput(e.target.value)}
          />
          <button type="submit" className={clsx(css.btn, css.btnPrimary)}>添加</button>
        </form>
        <div className={css.section}>
          {todos.length === 0 ? <p className={css.muted}>暂无待办事项。</p> : todos.map(t => (
            <div key={t.id} className={css.itemCard}>
              <label className={css.checkRow}>
                <input type="checkbox" checked={t.status === 'done'} disabled={updating} onChange={() => void toggleTodo(t)} />
                <span>{t.title}</span>
              </label>
            </div>
          ))}
        </div>
      </>
      {reminders.length > 0 && <section className={css.section}>
        <h3>提醒</h3>
        {reminders.map(item => <div key={item.id} className={css.itemCard}>
          <strong>{item.title}</strong>
          <span className={css.muted}>{item.status === 'due' ? '已到时间' : (item.due_at ? new Date(item.due_at).toLocaleString('zh-CN') : '')}</span>
        </div>)}
      </section>}
      {msg && <p className={css.status} role="status">{msg}</p>}
    </>
  )
}
