// Pure helpers for the companion rhythm console (no DOM / React imports so the
// node test runner can exercise them directly).

export interface RhythmView {
  session_id: string
  revision: number
  proactive: boolean | null
  quiet_start: string
  quiet_end: string
  max_bubbles: number | null
  stickers: boolean | null
  voice: boolean | null
  unanswered_count: number
}

export type Tri = '' | 'on' | 'off'

export interface RhythmDraft {
  proactive: Tri
  quiet_start: string
  quiet_end: string
  max_bubbles: '' | '1' | '2' | '3'
  stickers: Tri
  voice: Tri
}

export function triOf(value: boolean | null): Tri {
  return value === null ? '' : value ? 'on' : 'off'
}

export function boolOf(value: Tri): boolean | null {
  return value === '' ? null : value === 'on'
}

export function draftOf(view: RhythmView): RhythmDraft {
  return {
    proactive: triOf(view.proactive),
    quiet_start: view.quiet_start || '',
    quiet_end: view.quiet_end || '',
    max_bubbles: view.max_bubbles === null ? '' : String(view.max_bubbles) as RhythmDraft['max_bubbles'],
    stickers: triOf(view.stickers),
    voice: triOf(view.voice),
  }
}

export function etaText(due: string, now: number = Date.now()): string {
  const at = new Date(due).getTime()
  if (!Number.isFinite(at)) return ''
  const diff = at - now
  if (diff <= 0) return '已到时间'
  const minutes = Math.round(diff / 60000)
  if (minutes < 60) return `约 ${Math.max(1, minutes)} 分钟后`
  if (minutes < 24 * 60) return `约 ${(minutes / 60).toFixed(1)} 小时后`
  return `约 ${Math.round(minutes / 1440)} 天后`
}
