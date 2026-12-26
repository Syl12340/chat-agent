export interface Job {
  id: string
  kind: 'workspace_shell' | 'web_script' | 'local_job'
  updated?: string
  status: string
}

export type BoardJob = Job & { session: string; session_title?: string }
export interface JobBoardPage { items: BoardJob[]; next?: string; unavailable?: number }
export const inFlight = (status: string) => ['pending', 'running', 'queued', 'cancel_requested'].includes(status)

// The whole board is filtered, ordered and paged by the server. The client
// only asks for the next cursor; it never walks session pages by itself.
export function jobBoardUrl(activeOnly: boolean, cursor = '', limit = 20): string {
  const query = new URLSearchParams({ limit: String(limit) })
  if (activeOnly) query.set('active', '1')
  if (cursor) query.set('cursor', cursor)
  return `/api/jobs?${query.toString()}`
}

// Append the next page without showing the same job twice when a job moved
// between pages while the user was reading.
export function appendJobPage(current: BoardJob[], page: JobBoardPage): BoardJob[] {
  const seen = new Set(current.map(job => `${job.session}/${job.kind}/${job.id}`))
  return [...current, ...page.items.filter(job => {
    const key = `${job.session}/${job.kind}/${job.id}`
    if (seen.has(key)) return false
    seen.add(key)
    return true
  })]
}
