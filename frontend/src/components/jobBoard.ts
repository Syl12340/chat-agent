export interface Job {
  id: string
  kind: 'workspace_shell' | 'web_script' | 'local_job'
  updated?: string
  status: string
}

export type BoardJob = Job & { session: string }
export const inFlight = (status: string) => ['pending', 'running', 'queued', 'cancel_requested'].includes(status)

// Only fetch summaries. Each session endpoint enforces the same grants as its inspector.
export async function collectJobs(ids: string[], read: (id: string) => Promise<Job[] | null>, signal: AbortSignal) {
  const rows: BoardJob[] = []
  const unavailable = new Set<string>()
  let index = 0
  async function next() {
    while (!signal.aborted && index < ids.length) {
      const session = ids[index++]!
      try {
        const jobs = await read(session)
        for (const job of jobs || []) {
          if (!job.id) unavailable.add(session)
          else rows.push({ ...job, session })
        }
      } catch (err) {
        if (signal.aborted) return
        // A session without a workspace returns 404.
        if ((err as { status?: number })?.status !== 404) unavailable.add(session)
      }
    }
  }
  await Promise.all(Array.from({ length: Math.min(3, ids.length) }, next))
  rows.sort((a, b) => Number(inFlight(b.status)) - Number(inFlight(a.status)) ||
    (Date.parse(b.updated || '') || 0) - (Date.parse(a.updated || '') || 0) ||
    a.session.localeCompare(b.session) || a.id.localeCompare(b.id))
  return { rows, unavailable: unavailable.size }
}
