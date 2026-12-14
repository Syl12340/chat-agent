// Pure helpers behind InteractiveCharts. Kept out of the TSX file so node --test can
// import them directly, without a DOM or a JSX transform.

export type Fields = Record<string, unknown>

export type FlowLink = { label: string; to: string }
export type FlowNode = { id: string; title: string; links: FlowLink[] }

const object = (x: unknown): x is Fields => !!x && typeof x === 'object' && !Array.isArray(x)

/** Display text: a node title or edge label is truncated to keep the card readable. */
export const displayLabel = (s: unknown, fallback = '') =>
  typeof s === 'string' && s.trim() ? s.slice(0, 120) : fallback

/** Identity: the full trimmed id. Truncating it here made two long ids collide. */
export const flowID = (value: unknown): string => (typeof value === 'string' ? value.trim() : '')

/**
 * Validate and normalise a flow diagram. Nodes keep their full id for identity and
 * only the title is shortened for display; an edge refers to an id, not to a title.
 */
export function flowGraph(props: Fields): FlowNode[] | null {
  if (!Array.isArray(props.nodes) || !props.nodes.length || props.nodes.length > 32 ||
      !Array.isArray(props.edges) || props.edges.length > 64) return null
  const titles = new Map<string, string>()
  for (const n of props.nodes) {
    if (!object(n)) return null
    const id = flowID(n.id)
    const title = displayLabel(n.label)
    if (!id || !title || titles.has(id)) return null
    titles.set(id, title)
  }
  const graph = new Map<string, FlowLink[]>()
  for (const e of props.edges) {
    if (!object(e)) return null
    const from = flowID(e.from)
    const to = flowID(e.to)
    if (!titles.has(from) || !titles.has(to)) return null
    const list = graph.get(from) || []
    list.push({ to: titles.get(to)!, label: displayLabel(e.label) })
    graph.set(from, list)
  }
  return Array.from(titles, ([id, title]) => ({ id, title, links: graph.get(id) || [] }))
}

/**
 * A range input reports NaN when its value is empty or malformed. Ignoring that keeps
 * the previous value instead of poisoning every control that reads the state.
 */
export function clampControl(raw: number, min: number, max: number): number | undefined {
  if (!Number.isFinite(raw)) return undefined
  return Math.min(max, Math.max(min, raw))
}
