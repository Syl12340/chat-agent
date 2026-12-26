// Strict frontend contracts matching Go probe.Agent SSE events,
// internal/turns.ToolEvent, ApprovalRequest / DecisionRecord, and hostGrants.

export type ToolStatus =
  | 'running'
  | 'completed'
  | 'unfinished'
  | 'background'
  | 'approval_required'

export interface ToolViewMetadata {
  title?: string
  summary?: string
  kind?: string
  card?: string
  endpoint?: 'server' | 'local' | string
  presentation?: unknown
}

export interface ApprovalRequest {
  id?: string
  tool: string
  digest: string
  reason?: string
}

export interface DecisionRecord {
  approval_id?: string
  required?: boolean
  risk?: string
  outcome: 'skipped' | 'allowed' | 'refused' | 'unavailable' | string
  reason?: string
  question?: string
  choice?: string
  confidence?: number
  runner_up?: string
  margin?: number
  labels?: Record<string, number>
  approval?: ApprovalRequest
}

export interface ToolEvent {
  id: string
  operation_id?: string
  job_kind?: string
  job_id?: string
  job_status?: string
  name: string
  arguments?: string
  output?: string
  error?: string
  code?: string
  receipt?: string
  view?: ToolViewMetadata
  status?: ToolStatus | string
  elapsed_ms?: number
  approval?: ApprovalRequest
  decision?: DecisionRecord
  /** Live output delta accumulated during tool execution (tool_output_delta). */
  streamOutput?: string
}

export interface UsageStats {
  input_tokens?: number
  output_tokens?: number
  total_tokens?: number
  cache_read_tokens?: number
  cache_write_tokens?: number
  reasoning_tokens?: number
}

export interface CallTiming {
  ttft_ms?: number
  decode_ms?: number
  total_ms?: number
}

export interface TurnStats {
  usage?: UsageStats
  latest_prompt_tokens?: number
  context_window?: number
  steps?: number
  decode_ms?: number
  ttft_ms?: number
}

export interface MediaImageRef {
  id: string
  mime_type?: string
  url?: string
  width?: number
  height?: number
}

export interface TurnOrigin {
  kind?: string
  platform?: string
  account_id?: string
  conversation_kind?: string
  conversation_id?: string
  sender_id?: string
}

export type TurnStatus =
  | 'queued'
  | 'running'
  | 'completed'
  | 'failed'
  | 'canceled'
  | 'interrupted'
  | 'withdrawn'
  | 'supplement'

export interface TurnRecord {
  id: string
  sequence: number
  content: string
  mode: string
  status: TurnStatus | string
  batch_id?: string
  supplement_id?: string
  start_index: number
  end_index: number
  text?: string
  reasoning_content?: string
  tools?: ToolEvent[]
  error?: string
  created_at: string
  model?: string
  thinking?: string
  images?: MediaImageRef[]
  origin?: TurnOrigin
  stats?: TurnStats
  queue_disposition?: string
}

export interface ToolCallRef {
  id: string
  type?: string
  function: {
    name: string
    arguments?: string
  }
}

export interface ChatMessage {
  id?: string
  role: 'user' | 'assistant' | 'tool' | 'system' | string
  content: string
  tool_calls?: ToolCallRef[]
  tool_call_id?: string
  images?: MediaImageRef[]
  reasoning_content?: string
  interrupted?: boolean
  origin?: string
}

export interface RecoveryCheckpoint {
  request_id: string
  step: number
  history_end?: number
  plan?: string
}

export interface ChannelInfo {
  platform?: string
  conversation_kind?: string
  conversation_id?: string
}

export interface SessionHistoryPayload {
  message_offset?: number
  id: string
  messages: ChatMessage[]
  active: boolean
  role_id: string
  summary?: { content: string } | null
  turns: TurnRecord[]
  queue_paused?: boolean
  recovery?: RecoveryCheckpoint | null
  waiting?: {
    pending_operation_id: string
    waiting_tool: string
    receipt_status: string
    step: number
    pending_operations?: Array<{ tool: string; operation_id: string; status: string; stdout_offset?: number; stderr_offset?: number }>
  } | null
  activity?: { id: string; title?: string; kind?: string; progress?: string; revision?: number } | null
  channel?: ChannelInfo | null
  reply_rhythm?: string
  ui_context_floor?: number
  protocol_version?: number
  generation?: string
  resync?: boolean
}

export interface SessionInfo {
  id: string
  title: string
  updated_at: string
  role_id?: string
  unavailable?: boolean
  active?: boolean
  channel?: ChannelInfo | null
}

export interface HostToolsState {
  configured: boolean
  auto_grant: boolean
  instance?: string
  scope_label?: string
  tools: string[]
  workspace_available: boolean
  shell_available: boolean
  sessions: string[]
  env_sessions: string[]
  limit: number
}

export interface ArtifactItem {
  name?: string
  ref?: string
  download: string
  bytes?: number
  sha256?: string
}

export interface TaskContract {
  id: string
  runs?: Array<{
    operations?: Array<{
      artifacts?: ArtifactItem[]
    }>
  }>
}

export interface PresentationEffect {
  type: 'insert_draft' | 'copy' | 'toast' | 'open_https' | 'refresh' | 'replace_view' | 'patch_view' | string
  text?: string
  url?: string
  view?: PresentationView
  patch?: { revision?: number; root?: PresentationNode }
  operation_id?: string
}

export interface PresentationAction {
  id: string
  label: string
  expected_revision?: number
  effect: PresentationEffect
}

export interface PresentationNode {
  type: 'stack' | 'row' | 'text' | 'callout' | 'empty_state' | 'metric' | 'progress' | 'table' | 'actions' | string
  id?: string
  text?: string
  label?: string
  value?: string
  unit?: string
  tone?: 'muted' | 'info' | 'success' | 'warning' | 'danger' | string
  progress?: number
  headers?: string[]
  rows?: string[][]
  children?: PresentationNode[]
  actions?: PresentationAction[]
  component?: unknown
  formula?: string
  sliders?: Array<{label: string; unit?: string; min: number; max: number; step: number; default: number}>
}

export interface PresentationView {
  protocol?: string
  version?: number
  surface?: 'tool_card' | 'panel' | 'strip' | string
  id?: string
  revision?: number
  operation_id?: string
  title?: string
  turn_id?: string
  review?: { component_id: string }
  root?: PresentationNode
  fallback?: string
}

export interface PersistentSurfaceItem {
  id: string
  revision: number
  created_at: string
  updated_at?: string
  view: PresentationView
}

export interface ProbeSSEEventMap {
  ready: { id: string }
  text_delta: { text: string }
  thinking: { text?: string }
  reasoning_delta: { text: string }
  tool_start: ToolEvent
  tool_output_delta: { id: string; text: string; stream?: 'stdout' | 'stderr' }
  tool_result: ToolEvent
  checkpoint: RecoveryCheckpoint
  compaction_start: { active: boolean }
  compaction_done: { changed: boolean }
  usage: { usage?: UsageStats; timing?: CallTiming; stats?: TurnStats }
  done: { ok: boolean }
  canceled: { message?: string }
  error: { message: string; code?: string }
}

export type ProbeSSEEventName = keyof ProbeSSEEventMap

export type ProbeSSEEvent = {
  [K in ProbeSSEEventName]: { type: K; data: ProbeSSEEventMap[K] }
}[ProbeSSEEventName]
