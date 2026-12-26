// Host-side postMessage bridge policy for MCP App views. Mirrors
// internal/mcpapps/policy.go so the browser enforces the same allowlist.

export const MCP_APP_SANDBOX = 'allow-scripts'

export const MCP_APP_CSP =
  "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; " +
  "img-src data:; font-src data:; media-src data:; connect-src 'none'; frame-src 'none'; " +
  "object-src 'none'; base-uri 'none'; form-action 'none'"

export const MCP_APP_MAX_MESSAGE_BYTES = 256 * 1024

export const MCP_APP_METHODS = [
  'ui/initialize',
  'ui/notifications/initialized',
  'ui/notifications/size-changed',
  'ui/message',
  'ui/open-link',
  'ui/request-display-mode',
  'ui/update-model-context',
  'tools/call',
  'ping',
] as const

const allowedMethods: ReadonlySet<string> = new Set(MCP_APP_METHODS)

export interface McpAppRequest {
  id?: string | number
  method: string
  params?: unknown
}

function isNotification(method: string): boolean {
  return method.startsWith('ui/notifications/')
}

export function isAllowedMcpMethod(method: string): boolean {
  return allowedMethods.has(method)
}

/** Validates one inbound message against the host allowlist. Returns null for
 *  anything the host must ignore (malformed, not JSON-RPC 2.0, not allowed,
 *  or with the wrong id/notification shape). */
export function parseMcpAppMessage(data: unknown): McpAppRequest | null {
  if (typeof data !== 'object' || data === null || Array.isArray(data)) return null
  const record = data as Record<string, unknown>
  if (record.jsonrpc !== '2.0') return null
  const method = record.method
  if (typeof method !== 'string' || !isAllowedMcpMethod(method)) return null
  const hasId = record.id !== undefined && record.id !== null
  if (isNotification(method)) {
    if (hasId) return null
    return { method, params: record.params }
  }
  if (!hasId || (typeof record.id !== 'string' && typeof record.id !== 'number')) return null
  return { id: record.id as string | number, method, params: record.params }
}

/** A message only counts when it came from this frame's window (origin of a
 *  srcdoc iframe is the opaque "null"). */
export function isTrustedMcpAppSource(
  event: { source: unknown; origin: string },
  frame: { contentWindow: unknown } | null | undefined,
): boolean {
  return !!frame && event.source === frame.contentWindow && event.origin === 'null'
}

/** Injects the default-deny CSP meta into a view document before it becomes
 *  the iframe's srcDoc. */
export function sandboxedMcpAppDocument(html: string): string {
  const meta = `<meta http-equiv="Content-Security-Policy" content="${MCP_APP_CSP}">`
  const head = /<head[^>]*>/i.exec(html)
  if (head) {
    const at = head.index + head[0].length
    return html.slice(0, at) + meta + html.slice(at)
  }
  return `<!doctype html><html><head>${meta}</head><body>${html}</body></html>`
}
