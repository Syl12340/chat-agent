import type { ApprovalRequest, ToolEvent, ToolStatus } from '../types/events.ts'

/** 保留并扩展自 web/tool-view.js 的中文工具名映射表。 */
export const TOOL_LABELS: Readonly<Record<string, string>> = Object.freeze({
  get_current_time: '读取时间',
  web_search: '搜索网页',
  web_fetch: '读取网页',
  web_open: '打开网页',
  web_read: '阅读网页',
  web_exec: '网页执行',
  web_script: '网页脚本',
  memory_search: '回想记忆',
  memory_write: '记住内容',
  knowledge_manage: '整理资料',
  episode_propose: '提出事件',
  skill_load: '加载技能',
  todo_add: '添加待办',
  todo_list: '查看待办',
  todo_complete: '完成待办',
  reminder_add: '设置提醒',
  reminder_list: '查看提醒',
  reminder_cancel: '取消提醒',
  server_status: '服务器体检',
  server_releases: '发布与备份',
  server_logs: '服务日志',
  server_service: '服务详情',
  server_action: '运维动作',
  workspace_list: '查看工作区',
  workspace_read: '读取文件',
  workspace_search: '搜索工作区',
  workspace_write: '写入工作区',
  workspace_share: '发送文件',
  workspace_shell: '沙箱命令',
  workspace_exec: '工作区执行',
  local_workspace: '读取本机',
  local_workspace_write: '写入本机',
  local_action: '本机动作',
  local_file_share: '发送本机文件',
  courseware_list: '查看课件',
  courseware_read: '读取课件',
  study_surface_save: '保存学习面板',
  image_generate: '生成图片',
  image_health: '图像能力检查',
  image_status: '图片任务状态',
  image_cancel: '取消图片任务',
  shared_activity_open: '共同活动',
  shared_activity_update: '更新活动',
  care_preferences: '关怀设置',
  companion_preferences_update: '偏好设置',
  decide: '请求确认',
})

export const TOOL_STATUS_LABELS: Readonly<Record<ToolStatus, string>> = Object.freeze({
  background: '已转后台',
  running: '执行中',
  completed: '已完成',
  unfinished: '未完成',
  approval_required: '等待确认',
})

const DURATION_FLOOR_MS = 100

export function toolDisplayName(name: string, viewTitle?: string): string {
  if (viewTitle && viewTitle.trim()) return viewTitle.trim()
  return TOOL_LABELS[name] || name || '工具'
}

export function formatDurationMs(ms?: number): string {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms < DURATION_FLOOR_MS) return ''
  return ms < 1000 ? `${Math.round(ms)}ms` : `${(ms / 1000).toFixed(1)}s`
}

export function prettyJSON(text: string): string {
  const trimmed = text.trim()
  if (!trimmed.startsWith('{') && !trimmed.startsWith('[')) return text
  try {
    return JSON.stringify(JSON.parse(trimmed), null, 2)
  } catch {
    return text
  }
}

export function resolveToolStatus(data: ToolEvent, pending = false): ToolStatus {
  if (data.status && Object.hasOwn(TOOL_STATUS_LABELS, data.status)) {
    return data.status as ToolStatus
  }
  if (pending) return 'running'
  if (data.error) return 'unfinished'
  return 'completed'
}

export function describeToolEvent(data: ToolEvent, pending = false) {
  const status = resolveToolStatus(data, pending)
  const title = toolDisplayName(data.name, data.view?.title)
  const hint = data.view?.summary ? `「${data.view.summary}」` : ''
  const duration = formatDurationMs(data.elapsed_ms)
  const endpoint = data.view?.endpoint === 'server' ? '服务端' : data.view?.endpoint === 'local' ? '本地' : ''
  const rawBody = status === 'running' ? (data.streamOutput || '') : (data.error || data.output || data.streamOutput || '')
  return {
    status,
    title,
    hint,
    statusLabel: TOOL_STATUS_LABELS[status],
    context: [endpoint, duration].filter(Boolean).join(' · '),
    arguments: data.arguments || '',
    detail: status === 'running'
      ? (data.streamOutput ? data.streamOutput : '等待工具返回结果…')
      : (rawBody ? prettyJSON(rawBody) : TOOL_STATUS_LABELS[status]),
    empty: status !== 'running' && !rawBody,
  }
}

export function extractApprovalRequest(data: ToolEvent): ApprovalRequest | null {
  if (data.approval) return data.approval
  if (data.code === 'DECISION_NEEDS_APPROVAL' && data.decision?.approval) {
    return data.decision.approval
  }
  return null
}

/** 从 JSON 参数中提取最可读的目标标识（路径、域名/URL 或命令），供审批卡片展示。 */
export function extractApprovalTarget(rawArgs?: string): { kind: string; value: string } | null {
  if (!rawArgs) return null
  try {
    const parsed = JSON.parse(rawArgs) as Record<string, unknown>
    if (typeof parsed.command === 'string' && parsed.command.trim()) {
      const cwd = typeof parsed.cwd === 'string' && parsed.cwd.trim() ? `（目录：${parsed.cwd.trim()}）` : ''
      return { kind: '执行命令', value: `${parsed.command.trim()}${cwd}` }
    }
    for (const key of ['url', 'uri', 'domain', 'host']) {
      const val = parsed[key]
      if (typeof val === 'string' && val.trim()) {
        try {
          const u = new URL(val)
          return { kind: '目标地址', value: `${u.host}${u.pathname === '/' ? '' : u.pathname}` }
        } catch {
          return { kind: '目标域名', value: val.trim() }
        }
      }
    }
    for (const key of ['path', 'file', 'target', 'workspace', 'action', 'service', 'unit']) {
      const val = parsed[key]
      if (typeof val === 'string' && val.trim()) {
        return { kind: '目标对象', value: val.trim() }
      }
    }
  } catch {
    const trimmed = rawArgs.trim()
    if (trimmed) return { kind: '调用参数', value: trimmed.slice(0, 240) }
  }
  return null
}

export interface SearchResultLink {
  title: string
  url: string
}

export function parseSearchLinks(data: ToolEvent): SearchResultLink[] {
  if (data.view?.card !== 'search' || !data.output) return []
  try {
    const parsed = JSON.parse(data.output) as { results?: unknown } | unknown[]
    const items = Array.isArray(parsed) ? parsed : Array.isArray(parsed?.results) ? parsed.results : []
    return items
      .map(item => {
        const record = item as Record<string, unknown>
        return {
          title: String(record?.title || record?.name || '').trim(),
          url: String(record?.url || record?.link || '').trim(),
        }
      })
      .filter(item => item.url.startsWith('https://') && Boolean(item.title))
      .slice(0, 5)
  } catch {
    return []
  }
}

export interface CoursewareExcerptData {
  kind: 'list' | 'excerpt'
  documents?: Array<{ name: string; text_bytes?: number }>
  document?: string
  excerpt?: string
  raw?: Record<string, unknown>
}

export function parseCoursewareOutput(data: ToolEvent): CoursewareExcerptData | null {
  if ((data.name !== 'courseware_list' && data.name !== 'courseware_read') || !data.output) return null
  try {
    const value = JSON.parse(data.output) as Record<string, unknown>
    if (data.name === 'courseware_list') {
      const docs = Array.isArray(value.documents) ? (value.documents as Array<{ name: string; text_bytes?: number }>) : []
      if (!docs.length) return null
      return { kind: 'list', documents: docs.slice(0, 12) }
    }
    if (typeof value.document === 'string' && typeof value.excerpt === 'string') {
      return { kind: 'excerpt', document: value.document, excerpt: value.excerpt, raw: value }
    }
  } catch {
    return null
  }
  return null
}

export interface WorkspaceFileLink {
  name: string
  download_url: string
  bytes: number
  sha256: string
}

export function parseWorkspaceFileOutput(data: ToolEvent): WorkspaceFileLink | null {
  if ((data.name !== 'workspace_share' && data.name !== 'local_file_share') || !data.output) return null
  try {
    const value = JSON.parse(data.output) as Record<string, unknown>
    const candidate = data.name === 'local_file_share'
      ? (Array.isArray(value.artifacts) ? value.artifacts[0] : null) as Record<string, unknown> | null
      : value
    if (!candidate) return null
    const expectedPrefix = data.name === 'local_file_share' ? '/api/local-agent/artifacts/' : '/api/sessions/'
    if (data.name === 'workspace_share' && candidate.kind !== 'workspace_file') return null
    if (
      typeof candidate.name !== 'string' || !candidate.name ||
      typeof candidate.download_url !== 'string' || !candidate.download_url.startsWith(expectedPrefix) ||
      typeof candidate.bytes !== 'number' || !Number.isSafeInteger(candidate.bytes) ||
      candidate.bytes < 0 || candidate.bytes > 32 * 1024 * 1024 ||
      typeof candidate.sha256 !== 'string' || !/^[a-f0-9]{64}$/.test(candidate.sha256)
    ) {
      return null
    }
    return {
      name: candidate.name,
      download_url: candidate.download_url,
      bytes: candidate.bytes,
      sha256: candidate.sha256,
    }
  } catch {
    return null
  }
}

export function extractOperationId(data: ToolEvent): string | null {
  const allowed = data.name === 'workspace_shell' || data.name === 'web_script' ||
    data.name === 'local_job_start' || data.name === 'local_job_status'
  if (!allowed || data.error) return null
  if (data.operation_id && /^[a-z0-9_-]{1,128}$/i.test(data.operation_id)) return data.operation_id
  for (const raw of [data.receipt, data.output]) {
    if (!raw) continue
    try {
      const parsed = JSON.parse(raw) as { operation_id?: unknown }
      if (typeof parsed?.operation_id === 'string' && /^[a-z0-9_-]{1,128}$/i.test(parsed.operation_id)) {
        return parsed.operation_id
      }
    } catch {
      continue
    }
  }
  return null
}

// Image jobs use their own job_id (a 32-hex id) and a separate HTTP endpoint.
// Prefer the durable reference on the tool event; fall back to the receipt only
// when an older event has no job fields.
export function extractImageJobId(data: ToolEvent): string {
  if (data.job_kind === 'image' && data.job_id && /^[a-f0-9]{32}$/.test(data.job_id)) return data.job_id
  if (data.error) return ''
  try {
    const parsed = JSON.parse(data.output || '') as { job_id?: unknown }
    if (typeof parsed?.job_id === 'string' && /^[a-f0-9]{32}$/.test(parsed.job_id)) return parsed.job_id
  } catch {
    // Not a job receipt.
  }
  return ''
}
