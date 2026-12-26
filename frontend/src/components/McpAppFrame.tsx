import { useEffect, useRef } from 'react'
import {
  MCP_APP_SANDBOX,
  isTrustedMcpAppSource,
  parseMcpAppMessage,
  sandboxedMcpAppDocument,
  type McpAppRequest,
} from './mcpAppBridge.ts'

// McpAppFrame hosts one untrusted MCP App view. The frame only gets
// allow-scripts (never allow-same-origin), the CSP meta is injected into the
// srcdoc, and inbound postMessage traffic is ignored unless it came from this
// frame and matches the JSON-RPC allowlist.
export function McpAppFrame({ title, html, onRequest, className }: {
  title: string
  html: string
  onRequest?: (request: McpAppRequest) => void
  className?: string
}) {
  const ref = useRef<HTMLIFrameElement>(null)
  const handler = useRef(onRequest)
  handler.current = onRequest
  useEffect(() => {
    function receive(event: MessageEvent) {
      if (!isTrustedMcpAppSource(event, ref.current)) return
      const request = parseMcpAppMessage(event.data)
      if (!request) return
      handler.current?.(request)
    }
    window.addEventListener('message', receive)
    return () => window.removeEventListener('message', receive)
  }, [])
  return (
    <iframe
      ref={ref}
      className={className}
      title={title}
      sandbox={MCP_APP_SANDBOX}
      referrerPolicy="no-referrer"
      srcDoc={sandboxedMcpAppDocument(html)}
    />
  )
}
