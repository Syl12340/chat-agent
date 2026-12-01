import { useEffect, useState } from 'react'
import clsx from 'clsx'
import { chatStore, useChatStore } from '../store/chatStore.ts'
import css from './Modals.module.css'

type TabId = 'memory' | 'role' | 'tasks' | 'courseware' | 'care'

interface MemoryItem {
  id: string
  content: string
  status: string
  revision: number
  updated_at: string
}

interface TaskItem {
  id: string
  title: string
  completed?: boolean
  due_at?: string
}

interface CoursewareItem {
  id: string
  name: string
  text_bytes?: number
}

interface CareItem {
  id: string
  message: string
  status: string
  created_at: string
}

export function AgentPanelsModal({ open, onClose }: { open: boolean; onClose: () => void }) {
  const snap = useChatStore()
  const [tab, setTab] = useState<TabId>('memory')
  const [memories, setMemories] = useState<MemoryItem[]>([])
  const [memInput, setMemInput] = useState('')
  const [roleDoc, setRoleDoc] = useState<{ identity: string; rules: string; profile: string } | null>(null)
  const [roleFile, setRoleFile] = useState<'IDENTITY.md' | 'RULES.md' | 'PROFILE.md'>('IDENTITY.md')
  const [roleText, setRoleText] = useState('')
  const [todos, setTodos] = useState<TaskItem[]>([])
  const [todoInput, setTodoInput] = useState('')
  const [courseware, setCourseware] = useState<CoursewareItem[]>([])
  const [careItems, setCareItems] = useState<CareItem[]>([])
  const [msg, setMsg] = useState('')

  const roleId = snap.roleID || 'companion'

  const loadTab = async (target: TabId) => {
    setMsg('')
    try {
      if (target === 'memory') {
        const list = await chatStore.client.json<MemoryItem[]>(`/api/memory?role_id=${encodeURIComponent(roleId)}`)
        setMemories(Array.isArray(list) ? list : [])
      } else if (target === 'role') {
        const doc = await chatStore.client.json<{ identity: string; rules: string; profile: string }>(
          `/api/roles/${encodeURIComponent(roleId)}`,
        )
        setRoleDoc(doc)
        setRoleText(roleFile === 'IDENTITY.md' ? doc.identity : roleFile === 'RULES.md' ? doc.rules : doc.profile)
      } else if (target === 'tasks') {
        const list = await chatStore.client.json<TaskItem[]>(`/api/todos?role_id=${encodeURIComponent(roleId)}`)
        setTodos(Array.isArray(list) ? list : [])
      } else if (target === 'courseware') {
        const list = await chatStore.client.json<CoursewareItem[]>(`/api/courseware?role_id=${encodeURIComponent(roleId)}`)
        setCourseware(Array.isArray(list) ? list : [])
      } else if (target === 'care') {
        const list = await chatStore.client.json<CareItem[]>(`/api/care?role_id=${encodeURIComponent(roleId)}`)
        setCareItems(Array.isArray(list) ? list : [])
      }
    } catch (err) {
      setMsg((err as Error).message || '读取失败')
    }
  }

  useEffect(() => {
    if (open && snap.authenticated) {
      void loadTab(tab)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, tab, snap.authenticated])

  if (!open) return null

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
      await loadTab('memory')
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
      await loadTab('memory')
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
      await loadTab('memory')
      await chatStore.refreshMemoryCount()
    } catch (err) {
      setMsg((err as Error).message || '删除失败')
    }
  }

  const saveRoleDoc = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      const updated = await chatStore.client.json<{ identity: string; rules: string; profile: string }>(
        `/api/roles/${encodeURIComponent(roleId)}`,
        {
          method: 'PATCH',
          body: JSON.stringify({ file: roleFile, content: roleText }),
        },
      )
      setRoleDoc(updated)
      setMsg('角色文档已保存，新请求将使用更新后的设定。')
    } catch (err) {
      setMsg((err as Error).message || '保存失败')
    }
  }

  const addTodo = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!todoInput.trim()) return
    try {
      await chatStore.client.json(`/api/todos?role_id=${encodeURIComponent(roleId)}`, {
        method: 'POST',
        body: JSON.stringify({ title: todoInput.trim() }),
      })
      setTodoInput('')
      await loadTab('tasks')
    } catch (err) {
      setMsg((err as Error).message || '添加待办失败')
    }
  }

  const uploadCourseware = async (files: FileList | null) => {
    const file = files?.[0]
    if (!file) return
    const formData = new FormData()
    formData.append('file', file)
    try {
      await chatStore.client.request(`/api/courseware?role_id=${encodeURIComponent(roleId)}`, {
        method: 'POST',
        body: formData,
      })
      setMsg('课件已上传并完成提取。')
      await loadTab('courseware')
    } catch (err) {
      setMsg((err as Error).message || '上传失败')
    }
  }

  return (
    <div className={css.backdrop} role="dialog" aria-modal="true" aria-labelledby="spa-agent-panels-title" onClick={e => { if (e.target === e.currentTarget) onClose() }}>
      <div className={css.modal}>
        <header className={css.modalHeader}>
          <h2 id="spa-agent-panels-title">记忆、角色与学习工作台</h2>
          <button type="button" className={css.closeBtn} aria-label="关闭工作台" onClick={onClose}>×</button>
        </header>

        <div className={css.tabs} role="tablist">
          {(
            [
              ['memory', '记忆管理'],
              ['role', '角色设定'],
              ['tasks', '待办'],
              ['courseware', '课件资料'],
              ['care', '关怀收件箱'],
            ] as const
          ).map(([id, label]) => (
            <button
              key={id}
              type="button"
              role="tab"
              aria-selected={tab === id}
              className={clsx(css.tabBtn, tab === id && css.tabBtnActive)}
              onClick={() => setTab(id)}
            >
              {label}
            </button>
          ))}
        </div>

        <div className={css.modalBody}>
          {tab === 'memory' && (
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
                    <div key={item.id} className={css.itemCard}>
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
          )}

          {tab === 'role' && (
            <form onSubmit={e => void saveRoleDoc(e)} className={css.section}>
              <label className={css.field}>
                <span>编辑文档</span>
                <select
                  value={roleFile}
                  onChange={e => {
                    const next = e.target.value as 'IDENTITY.md' | 'RULES.md' | 'PROFILE.md'
                    setRoleFile(next)
                    if (roleDoc) {
                      setRoleText(next === 'IDENTITY.md' ? roleDoc.identity : next === 'RULES.md' ? roleDoc.rules : roleDoc.profile)
                    }
                  }}
                >
                  <option value="IDENTITY.md">人格 · IDENTITY.md</option>
                  <option value="RULES.md">规则 · RULES.md</option>
                  <option value="PROFILE.md">风格 · PROFILE.md</option>
                </select>
              </label>
              <label className={css.field}>
                <span>文档内容</span>
                <textarea rows={9} value={roleText} onChange={e => setRoleText(e.target.value)} />
              </label>
              <button type="submit" className={clsx(css.btn, css.btnPrimary)}>保存当前文档</button>
            </form>
          )}

          {tab === 'tasks' && (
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
                    <span>{t.completed ? '✓ ' : ''}{t.title}</span>
                  </div>
                ))}
              </div>
            </>
          )}

          {tab === 'courseware' && (
            <div className={css.section}>
              <label className={css.field}>
                <span>上传课件（PDF、Markdown、TXT、HTML、DOCX、PPTX）</span>
                <input type="file" onChange={e => void uploadCourseware(e.target.files)} />
              </label>
              {courseware.length === 0 ? (
                <p className={css.muted}>暂无已上传课件。</p>
              ) : (
                courseware.map(doc => (
                  <div key={doc.id} className={css.itemCard}>
                    <strong>{doc.name}</strong>
                    <span className={css.muted}>{Math.max(1, Math.ceil((doc.text_bytes || 0) / 1024))} KB 文本</span>
                  </div>
                ))
              )}
            </div>
          )}

          {tab === 'care' && (
            <div className={css.section}>
              {careItems.length === 0 ? (
                <p className={css.muted}>暂无关怀收件箱消息。</p>
              ) : (
                careItems.map(item => (
                  <div key={item.id} className={css.itemCard}>
                    <p style={{ margin: 0 }}>{item.message}</p>
                    <span className={css.muted}>{item.status} · {new Date(item.created_at).toLocaleString('zh-CN')}</span>
                  </div>
                ))
              )}
            </div>
          )}

          {msg && <p className={css.status}>{msg}</p>}
        </div>
      </div>
    </div>
  )
}
