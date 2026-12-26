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

/** UTF-8 byte length of one inbound message: strings are measured as-is,
 *  objects after JSON serialisation. null means "not serialisable". */
function messageByteLength(data: unknown): number | null {
  const encoder = new TextEncoder()
  if (typeof data === 'string') return encoder.encode(data).byteLength
  try {
    const serialized = JSON.stringify(data)
    if (serialized === undefined) return null
    return encoder.encode(serialized).byteLength
  } catch {
    return null
  }
}

/** Validates one inbound message against the host allowlist. Returns null for
 *  anything the host must ignore (malformed, not JSON-RPC 2.0, not allowed,
 *  or with the wrong id/notification shape). */
export function parseMcpAppMessage(data: unknown): McpAppRequest | null {
  const bytes = messageByteLength(data)
  if (bytes === null || bytes > MCP_APP_MAX_MESSAGE_BYTES) return null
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

/** Replaces every HTML comment (including an unterminated one) with spaces of
 *  the same length. Tag searches then keep their offsets but never match
 *  inside a comment like `<!-- <head> -->`. */
function maskHtmlComments(html: string): string {
  let out = ''
  let i = 0
  while (i < html.length) {
    const start = html.indexOf('<!--', i)
    if (start < 0) {
      out += html.slice(i)
      break
    }
    out += html.slice(i, start)
    const end = html.indexOf('-->', start + 4)
    if (end < 0) {
      out += ' '.repeat(html.length - start)
      break
    }
    out += ' '.repeat(end + 3 - start)
    i = end + 3
  }
  return out
}

/** Removes untrusted CSP <meta> and <base> tags (outside comments) so a view
 *  cannot override the host CSP or rewrite how its relative URLs resolve. */
function stripUntrustedPolicyTags(html: string): string {
  const masked = maskHtmlComments(html)
  const ranges: Array<[number, number]> = []
  const collect = (re: RegExp, test: (tag: string) => boolean) => {
    for (const match of masked.matchAll(re)) {
      const at = match.index ?? 0
      if (test(match[0].toLowerCase())) ranges.push([at, at + match[0].length])
    }
  }
  collect(/<meta\b[^>]*>/gi, tag => /\bhttp-equiv\s*=\s*(?:"content-security-policy"|'content-security-policy'|content-security-policy)/i.test(tag))
  collect(/<base\b[^>]*>/gi, () => true)
  if (!ranges.length) return html
  let out = html
  for (const [start, end] of ranges.sort((a, b) => b[0] - a[0])) {
    out = out.slice(0, start) + out.slice(end)
  }
  return out
}

/** Injects the default-deny CSP meta into a view document before it becomes
 *  the iframe's srcDoc. Commented-out tags are ignored, untrusted CSP/base
 *  tags are stripped, and the meta always ends up before any script. */
export function sandboxedMcpAppDocument(html: string): string {
  const clean = stripUntrustedPolicyTags(html)
  const masked = maskHtmlComments(clean)
  const meta = `<meta http-equiv="Content-Security-Policy" content="${MCP_APP_CSP}">`
  const head = /<head(?:\s[^>]*)?>/i.exec(masked)
  const script = /<script\b/i.exec(masked)
  if (head && (!script || head.index < script.index)) {
    const at = head.index + head[0].length
    return clean.slice(0, at) + meta + clean.slice(at)
  }
  // No trustworthy head before the first script: start one at the very top of
  // the document so the CSP always governs the scripts that follow.
  const doctype = /^\s*<!doctype[^>]*>/i.exec(masked)
  if (doctype) {
    const at = doctype.index + doctype[0].length
    return clean.slice(0, at) + `<head>${meta}</head>` + clean.slice(at)
  }
  return `<head>${meta}</head>` + clean
}
