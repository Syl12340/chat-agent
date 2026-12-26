// One derived, single-line status for the quiet capsule above the composer.
// It only states what the host already knows: no polling state invents events.

export type StatusKind = 'thinking' | 'running' | 'awaiting_approval' | 'reconnecting'

export interface StatusCapsule {
  kind: StatusKind
  label: string
  detail?: string
}

export interface CapsuleInput {
  isStreaming: boolean
  transportPhase?: string
  approvalPending: number
  activeJobs: number
}

export function statusCapsule(input: CapsuleInput): StatusCapsule | null {
  if (input.approvalPending > 0) {
    return { kind: 'awaiting_approval', label: `${input.approvalPending} 项操作等待审批`, detail: '点击查看' }
  }
  if (input.transportPhase === 'reconnecting' || input.transportPhase === 'offline') {
    return {
      kind: 'reconnecting',
      label: input.transportPhase === 'offline' ? '连接已断开，等待恢复' : '正在重新连接…',
    }
  }
  if (input.isStreaming) return { kind: 'thinking', label: '正在思考…' }
  if (input.activeJobs > 0) {
    return { kind: 'running', label: `${input.activeJobs} 个后台任务运行中`, detail: '点击查看' }
  }
  return null
}

/** Tools waiting for an approval decision in the visible transcript. */
export function countPendingApprovals(
  turns: Array<{ steps?: Array<{ tool?: { status?: string } }> }> | undefined,
): number {
  let count = 0
  for (const turn of turns || []) {
    for (const step of turn.steps || []) {
      if (step.tool?.status === 'approval_required') count += 1
    }
  }
  return count
}
