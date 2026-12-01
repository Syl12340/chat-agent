import type { ToolEvent } from '../types/events.ts'

export interface WebSourceEntry {
  url: string
  title: string
  text: string
  kind: 'search' | 'page'
  citation: string
  observed: string
  offset: number
  truncated: boolean
}

export function sourceURL(value: unknown): string {
  if (typeof value !== 'string' || !value) return ''
  try {
    const url = new URL(value)
    return ['https:', 'http:'].includes(url.protocol) && !url.username && !url.password ? url.href : ''
  } catch {
    return ''
  }
}

export function collectSources(tools: readonly ToolEvent[] | undefined): WebSourceEntry[] {
  const sources = new Map<string, WebSourceEntry>()
  const add = (raw: Record<string, unknown>, kind: 'search' | 'page', citation = '') => {
    const url = sourceURL(raw?.url || raw?.link)
    if (!url) return
    const revision = raw.revision || raw.page_revision
    const reference =
      citation ||
      (typeof raw.citation === 'string' ? raw.citation : '') ||
      (raw.page_id && revision ? `${String(raw.page_id)}@${String(revision)}` : '')
    const rawText = kind === 'search' ? raw.snippet : (raw.content ?? raw.excerpt)
    const offset = typeof raw.offset === 'number' && Number.isSafeInteger(raw.offset) ? raw.offset : 0
    const key = `${url}|${reference || kind}|${offset}`
    let fallbackHost = ''
    try {
      fallbackHost = new URL(url).hostname
    } catch {
      fallbackHost = url
    }
    const entry: WebSourceEntry = {
      url,
      title: String(raw.title || raw.name || fallbackHost),
      text: typeof rawText === 'string' ? rawText : '',
      kind,
      citation: reference,
      observed: typeof raw.observed_at === 'string' ? raw.observed_at : '',
      offset,
      truncated: Boolean(raw.truncated),
    }
    const old = sources.get(key)
    if (!old || entry.text.length > old.text.length) {
      sources.set(key, entry)
    }
  }

  for (const tool of tools || []) {
    if (!['web_search', 'web_fetch', 'web_open', 'web_read'].includes(tool.name) || !tool.output || tool.error) {
      continue
    }
    let value: unknown
    try {
      value = JSON.parse(tool.output)
    } catch {
      continue
    }
    if (tool.name === 'web_search') {
      const obj = value as { results?: unknown } | unknown[]
      const rows = Array.isArray(obj) ? obj : obj?.results
      for (const row of Array.isArray(rows) ? rows : []) {
        if (row && typeof row === 'object') add(row as Record<string, unknown>, 'search')
      }
    } else if (value && typeof value === 'object') {
      const obj = value as { page?: unknown; citation?: string }
      if (obj.page && typeof obj.page === 'object') {
        add(obj.page as Record<string, unknown>, 'page', typeof obj.citation === 'string' ? obj.citation : '')
      } else {
        add(obj as Record<string, unknown>, 'page')
      }
    }
  }
  return [...sources.values()]
}

export function sourceLocation(source: WebSourceEntry): string {
  return [
    source.kind === 'search' ? '搜索摘要 · 尚不代表已阅读全文' : '本次工具记录的网页片段',
    source.citation,
    source.offset ? `偏移 ${source.offset}` : '',
    source.observed,
    source.truncated ? '内容已截断' : '',
    source.url,
  ]
    .filter(Boolean)
    .join(' · ')
}
