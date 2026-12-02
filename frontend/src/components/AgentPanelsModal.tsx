import { useCallback, useEffect, useState } from 'react'
import clsx from 'clsx'
import { useModalFocus } from '../hooks/useModalFocus.ts'
import { chatStore, useChatStore } from '../store/chatStore.ts'
import css from './Modals.module.css'

export type AgentPanelTab =
  | 'memory'
  | 'role'
  | 'proposals'
  | 'companion'
  | 'tasks'
  | 'activities'
  | 'courseware'
  | 'topics'
  | 'life'
  | 'care'
  | 'local-agent'

interface MemoryItem {
  id: string
  content: string
  status: string
  revision: number
  updated_at: string
}

interface RoleProposalItem {
  id: string
  file: string
  content: string
  reason: string
  status: string
  revision: number
  created_at: string
}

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

interface TaskItem {
  id: string
  title: string
  completed?: boolean
  due_at?: string
}

interface ActivityItem {
  id: string
  kind: string
  title: string
  goal: string
  progress: string
  status: string
  revision: number
}

interface CoursewareItem {
  id: string
  name: string
  text_bytes?: number
}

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

interface EpisodeItem {
  id: string
  title: string
  content: string
  status: string
  revision: number
  created_at: string
}

interface CareItem {
  id: string
  message: string
  status: string
  created_at: string
}

interface LocalAgentDevice {
  device_id: string
  online: boolean
  capabilities?: string[]
  actions?: string[]
  last_seen?: string
}

interface LocalAgentOperation {
  operation_id: string
  kind: string
  status: string
  device_id: string
  target?: string
  output?: string
  error?: string
}

const TABS: ReadonlyArray<readonly [AgentPanelTab, string]> = [
  ['memory', '记忆管理'],
  ['role', '角色设定'],
  ['proposals', '设定提案'],
  ['companion', '陪伴偏好'],
  ['tasks', '待办'],
  ['activities', '共同活动'],
  ['courseware', '课件资料'],
  ['topics', '共同话题'],
  ['life', '生活事件'],
  ['care', '关怀收件箱'],
  ['local-agent', '本机代理'],
]

type PanelProps = {
  open: boolean
  initialTab?: AgentPanelTab
  onClose: () => void
  embedded?: boolean
  allowedTabs?: AgentPanelTab[]
}

export function AgentPanelsModal(props: PanelProps) {
  const snap = useChatStore()
  const roleId = snap.roleID || 'companion'
  if (!snap.authenticated) return null
  return <AgentPanelDrafts {...props} roleId={roleId} />
}

function AgentPanelDrafts({ roleId, initialTab = 'memory', ...props }: PanelProps & { roleId: string }) {
  const [tab, setTab] = useState<AgentPanelTab>(initialTab)
  const [roleDrafts, setRoleDrafts] = useState<Record<string, string>>({})
  useEffect(() => {
    if (props.open) setTab(initialTab)
  }, [props.open, initialTab])
  return <RolePanels key={roleId} {...props} roleId={roleId} tab={tab} setTab={setTab}
    roleDrafts={roleDrafts} setRoleDrafts={setRoleDrafts} />
}

function RolePanels({
  open,
  onClose,
  embedded = false,
  allowedTabs,
  roleId,
  roleDrafts,
  setRoleDrafts,
  tab,
  setTab,
}: PanelProps & {
  roleId: string
  tab: AgentPanelTab
  setTab: (tab: AgentPanelTab) => void
  roleDrafts: Record<string, string>
  setRoleDrafts: React.Dispatch<React.SetStateAction<Record<string, string>>>
}) {
  const modalRef = useModalFocus(open && !embedded, onClose)
  const snap = useChatStore()
  const [memories, setMemories] = useState<MemoryItem[]>([])
  const [memInput, setMemInput] = useState('')
  const [roleDoc, setRoleDoc] = useState<{ identity: string; rules: string; profile: string } | null>(null)
  const [roleFile, setRoleFile] = useState<'IDENTITY.md' | 'RULES.md' | 'PROFILE.md'>('IDENTITY.md')
  const [savingRole, setSavingRole] = useState(false)
  const draftKey = `${roleId}:${roleFile}`
  const roleText = roleDrafts[draftKey] ?? (roleFile === 'IDENTITY.md' ? roleDoc?.identity : roleFile === 'RULES.md' ? roleDoc?.rules : roleDoc?.profile) ?? ''
  const [proposals, setProposals] = useState<RoleProposalItem[]>([])
  const [companionSnap, setCompanionSnap] = useState<CompanionSnapshot | null>(null)
  const [companionForm, setCompanionForm] = useState<CompanionPrefs>({
    preferred_name: '',
    reply_length: 'default',
    reply_rhythm: 'default',
    tone: 'default',
    advice: 'default',
    questions: 'default',
  })
  const [todos, setTodos] = useState<TaskItem[]>([])
  const [todoInput, setTodoInput] = useState('')
  const [activities, setActivities] = useState<ActivityItem[]>([])
  const [activityTitle, setActivityTitle] = useState('')
  const [activityKind, setActivityKind] = useState('reading')
  const [courseware, setCourseware] = useState<CoursewareItem[]>([])
  const [topicSettings, setTopicSettings] = useState<TopicSettings | null>(null)
  const [topicRecords, setTopicRecords] = useState<TopicRecord[]>([])
  const [topicQueriesText, setTopicQueriesText] = useState('')
  const [episodes, setEpisodes] = useState<EpisodeItem[]>([])
  const [episodeTitle, setEpisodeTitle] = useState('')
  const [episodeContent, setEpisodeContent] = useState('')
  const [careItems, setCareItems] = useState<CareItem[]>([])
  const [localDevices, setLocalDevices] = useState<LocalAgentDevice[]>([])
  const [localOperations, setLocalOperations] = useState<LocalAgentOperation[]>([])
  const [msg, setMsg] = useState('')

  const [tabRevisions, setTabRevisions] = useState<Partial<Record<AgentPanelTab, number>>>({})
  const revision = tabRevisions[tab] ?? 0
  const reloadTab = (target: AgentPanelTab) =>
    setTabRevisions(previous => ({ ...previous, [target]: (previous[target] ?? 0) + 1 }))

  const loadTab = useCallback(async (target: AgentPanelTab, signal: AbortSignal) => {
    const read = <T,>(url: string) => chatStore.client.json<T>(url, { signal })
    try {
      if (target === 'memory') {
        const list = await read<MemoryItem[]>(`/api/memory?role_id=${encodeURIComponent(roleId)}`)
        if (signal.aborted) return
        setMemories(Array.isArray(list) ? list : [])
      } else if (target === 'role') {
        const doc = await read<{ identity: string; rules: string; profile: string }>(
          `/api/roles/${encodeURIComponent(roleId)}`,
        )
        if (signal.aborted) return
        setRoleDoc(doc)
      } else if (target === 'proposals') {
        const list = await read<RoleProposalItem[]>(`/api/roles/${encodeURIComponent(roleId)}/proposals`)
        if (signal.aborted) return
        setProposals(Array.isArray(list) ? list : [])
      } else if (target === 'companion') {
        const data = await read<CompanionSnapshot>(`/api/roles/${encodeURIComponent(roleId)}/companion`)
        if (signal.aborted) return
        setCompanionSnap(data)
        setCompanionForm(data.preferences)
      } else if (target === 'tasks') {
        const list = await read<TaskItem[]>(`/api/todos?role_id=${encodeURIComponent(roleId)}`)
        if (signal.aborted) return
        setTodos(Array.isArray(list) ? list : [])
      } else if (target === 'activities') {
        const list = await read<ActivityItem[]>(`/api/activities?role_id=${encodeURIComponent(roleId)}`)
        if (signal.aborted) return
        setActivities(Array.isArray(list) ? list : [])
      } else if (target === 'courseware') {
        const list = await read<CoursewareItem[]>(`/api/courseware?role_id=${encodeURIComponent(roleId)}`)
        if (signal.aborted) return
        setCourseware(Array.isArray(list) ? list : [])
      } else if (target === 'topics') {
        const [settings, records] = await Promise.all([
          read<TopicSettings>(`/api/topics/settings?role_id=${encodeURIComponent(roleId)}`),
          read<TopicRecord[]>(`/api/topics?role_id=${encodeURIComponent(roleId)}`),
        ])
        if (signal.aborted) return
        setTopicSettings(settings)
        setTopicQueriesText((settings.queries || []).join('\n'))
        setTopicRecords(Array.isArray(records) ? records : [])
      } else if (target === 'life') {
        const list = await read<EpisodeItem[]>(`/api/episodes?role_id=${encodeURIComponent(roleId)}`)
        if (signal.aborted) return
        setEpisodes(Array.isArray(list) ? list : [])
      } else if (target === 'care') {
        const list = await read<CareItem[]>(`/api/care?role_id=${encodeURIComponent(roleId)}`)
        if (signal.aborted) return
        setCareItems(Array.isArray(list) ? list : [])
      } else if (target === 'local-agent') {
        const status = await read<{
          devices?: LocalAgentDevice[]
          operations?: LocalAgentOperation[]
        }>('/api/local-agent/status')
        if (signal.aborted) return
        setLocalDevices(Array.isArray(status?.devices) ? status.devices : [])
        setLocalOperations(Array.isArray(status?.operations) ? status.operations : [])
      }
    } catch (err) {
      if (!signal.aborted) setMsg((err as Error).message || '读取失败')
    }
  }, [roleId])

  useEffect(() => {
    if (!open || !snap.authenticated) return
    const controller = new AbortController()
    void loadTab(tab, controller.signal)
    return () => controller.abort()
  }, [open, tab, snap.authenticated, revision, loadTab])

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
      reloadTab('memory')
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
      reloadTab('memory')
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
      reloadTab('memory')
      await chatStore.refreshMemoryCount()
    } catch (err) {
      setMsg((err as Error).message || '删除失败')
    }
  }

  const saveRoleDoc = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!roleDoc || savingRole) return
    setSavingRole(true)
    try {
      const updated = await chatStore.client.json<{ identity: string; rules: string; profile: string }>(
        `/api/roles/${encodeURIComponent(roleId)}`,
        {
          method: 'PATCH',
          body: JSON.stringify({ file: roleFile, content: roleText }),
        },
      )
      setRoleDoc(updated)
      setRoleDrafts(current => {
        if (current[draftKey] !== roleText) return current
        const next = { ...current }
        delete next[draftKey]
        return next
      })
      reloadTab('role')
      setMsg('角色文档已保存，新请求将使用更新后的设定。')
    } catch (err) {
      setMsg((err as Error).message || '保存失败')
    } finally {
      setSavingRole(false)
    }
  }

  const reviewProposal = async (item: RoleProposalItem, action: 'approve' | 'reject') => {
    try {
      await chatStore.client.json(
        `/api/roles/${encodeURIComponent(roleId)}/proposals/${encodeURIComponent(item.id)}`,
        {
          method: 'PATCH',
          body: JSON.stringify({ action, revision: item.revision }),
        },
      )
      setMsg(action === 'approve' ? '提案已应用到角色设定。' : '已拒绝该设定提案。')
      reloadTab('proposals')
    } catch (err) {
      setMsg((err as Error).message || '处理提案失败')
    }
  }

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

  const addTodo = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!todoInput.trim()) return
    try {
      await chatStore.client.json(`/api/todos?role_id=${encodeURIComponent(roleId)}`, {
        method: 'POST',
        body: JSON.stringify({ title: todoInput.trim() }),
      })
      setTodoInput('')
      reloadTab('tasks')
    } catch (err) {
      setMsg((err as Error).message || '添加待办失败')
    }
  }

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
      reloadTab('activities')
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
      reloadTab('life')
    } catch (err) {
      setMsg((err as Error).message || '保存事件失败')
    }
  }

  const cancelLocalOperation = async (operationId: string) => {
    try {
      await chatStore.client.json(`/api/local-agent/operations/${encodeURIComponent(operationId)}/cancel`, {
        method: 'POST',
      })
      reloadTab('local-agent')
    } catch (err) {
      setMsg((err as Error).message || '取消任务失败')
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
      reloadTab('courseware')
    } catch (err) {
      setMsg((err as Error).message || '上传失败')
    }
  }

  return (
    <div ref={modalRef} tabIndex={-1} className={embedded ? css.embeddedPanel : css.backdrop} role={embedded ? undefined : 'dialog'} aria-modal={embedded ? undefined : true} aria-labelledby={embedded ? undefined : 'spa-agent-panels-title'} onClick={e => { if (!embedded && e.target === e.currentTarget) onClose() }}>
      <div data-unsaved={Object.keys(roleDrafts).length > 0 ? "true" : undefined} className={embedded ? css.embeddedPanel : css.modal}>
        {!embedded && <header className={css.modalHeader}>
          <h2 id="spa-agent-panels-title">资料与活动</h2>
          <button type="button" className={css.closeBtn} aria-label="关闭工作台" onClick={onClose}>×</button>
        </header>}

        <div className={css.tabs} role="tablist">
          {TABS.filter(([id]) => !allowedTabs || allowedTabs.includes(id)).map(([id, label]) => (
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
                  onChange={e => setRoleFile(e.target.value as typeof roleFile)}
                >
                  <option value="IDENTITY.md">人格 · IDENTITY.md</option>
                  <option value="RULES.md">规则 · RULES.md</option>
                  <option value="PROFILE.md">风格 · PROFILE.md</option>
                </select>
              </label>
              <label className={css.field}>
                <span>文档内容</span>
                <textarea rows={9} value={roleText} disabled={!roleDoc} onChange={e => {
                  const value = e.target.value
                  setRoleDrafts(current => ({ ...current, [draftKey]: value }))
                }} />
              </label>
              <button type="submit" disabled={!roleDoc || savingRole} className={clsx(css.btn, css.btnPrimary)}>保存当前文档</button>
              {roleDrafts[draftKey] !== undefined && <p data-unsaved="true" className={css.hint} role="status">有未保存的修改，切换页面会保留草稿；关闭设置前请保存。</p>}
            </form>
          )}

          {tab === 'proposals' && (
            <div className={css.section}>
              {proposals.length === 0 ? (
                <p className={css.muted}>暂无待审核的角色设定修改提案。</p>
              ) : (
                proposals.map(item => (
                  <div key={item.id} className={css.itemCard}>
                    <div className={css.row}>
                      <strong>{item.file}</strong>
                      <span className={css.muted}>{item.status}</span>
                    </div>
                    {item.reason && <p className={css.muted}>{item.reason}</p>}
                    <pre className={css.codeBox}>{item.content}</pre>
                    {item.status === 'pending' && (
                      <div className={css.row}>
                        <button type="button" className={clsx(css.btn, css.btnPrimary)} onClick={() => void reviewProposal(item, 'approve')}>批准应用</button>
                        <button type="button" className={clsx(css.btn, css.btnDanger)} onClick={() => void reviewProposal(item, 'reject')}>拒绝</button>
                      </div>
                    )}
                  </div>
                ))
              )}
            </div>
          )}

          {tab === 'companion' && (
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

          {tab === 'activities' && (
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

          {tab === 'topics' && (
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
          )}

          {tab === 'life' && (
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

          {tab === 'local-agent' && (
            <div className={css.section}>
              <h3>执行设备</h3>
              {localDevices.length === 0 ? (
                <p className={css.muted}>没有已连接的远程执行端（桌面本地版直接使用内置工作区）。</p>
              ) : (
                localDevices.map(dev => (
                  <div key={dev.device_id} className={css.itemCard}>
                    <strong>{dev.device_id}</strong>
                    <span className={css.muted}>
                      {dev.online ? '在线' : '离线'}
                      {dev.capabilities?.length ? ` · ${dev.capabilities.join(' / ')}` : ''}
                    </span>
                  </div>
                ))
              )}
              <h3>本机任务</h3>
              {localOperations.length === 0 ? (
                <p className={css.muted}>暂无本机代理任务记录。</p>
              ) : (
                localOperations.map(op => (
                  <div key={op.operation_id} className={css.itemCard}>
                    <div className={css.row}>
                      <strong>{`${op.kind} · ${op.target || op.operation_id}`}</strong>
                      <span className={css.muted}>{op.status}</span>
                    </div>
                    {op.error && <p className={css.status}>{op.error}</p>}
                    {(op.status === 'queued' || op.status === 'running') && (
                      <button type="button" className={clsx(css.btn, css.btnDanger)} onClick={() => void cancelLocalOperation(op.operation_id)}>
                        请求取消
                      </button>
                    )}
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
