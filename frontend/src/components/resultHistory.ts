// The editor's in-memory version stack: the previous body text before each
// accepted rewrite step, capped so a long session cannot grow without bound.
export const RESULT_HISTORY_LIMIT = 20

export function pushResultHistory(history: string[], previous: string): string[] {
  if (history.length > 0 && history[history.length - 1] === previous) return history
  const next = [...history, previous]
  return next.length > RESULT_HISTORY_LIMIT ? next.slice(next.length - RESULT_HISTORY_LIMIT) : next
}

export function undoResultHistory(history: string[]): { body: string | null; history: string[] } {
  if (history.length === 0) return { body: null, history }
  return { body: history[history.length - 1]!, history: history.slice(0, -1) }
}
