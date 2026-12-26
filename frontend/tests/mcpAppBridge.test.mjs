import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  MCP_APP_CSP,
  MCP_APP_MAX_MESSAGE_BYTES,
  MCP_APP_METHODS,
  MCP_APP_SANDBOX,
  isAllowedMcpMethod,
  isTrustedMcpAppSource,
  parseMcpAppMessage,
  sandboxedMcpAppDocument,
} from '../src/components/mcpAppBridge.ts'

test('sandbox is scripts only and CSP is default-deny', () => {
  assert.equal(MCP_APP_SANDBOX, 'allow-scripts')
  assert.ok(!MCP_APP_SANDBOX.includes('allow-same-origin'))
  assert.ok(MCP_APP_CSP.includes("default-src 'none'"))
  assert.ok(MCP_APP_CSP.includes("connect-src 'none'"))
  assert.ok(!MCP_APP_CSP.includes('*'))
})

test('postMessage allowlist mirrors the Go policy', () => {
  for (const method of MCP_APP_METHODS) assert.ok(isAllowedMcpMethod(method), method)
  assert.equal(isAllowedMcpMethod('exec'), false)
  assert.equal(parseMcpAppMessage({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'x' } })?.method, 'tools/call')
  assert.deepEqual(parseMcpAppMessage({ jsonrpc: '2.0', method: 'ui/notifications/size-changed', params: { height: 10 } }), {
    method: 'ui/notifications/size-changed',
    params: { height: 10 },
  })
  assert.equal(parseMcpAppMessage({ jsonrpc: '2.0', id: 1, method: 'exec' }), null)
  assert.equal(parseMcpAppMessage({ jsonrpc: '1.0', id: 1, method: 'ping' }), null)
  assert.equal(parseMcpAppMessage({ jsonrpc: '2.0', id: 1, method: 'ui/notifications/initialized' }), null)
  assert.equal(parseMcpAppMessage({ jsonrpc: '2.0', method: 'tools/call' }), null)
  assert.equal(parseMcpAppMessage('nope'), null)
})

test('messages are only trusted from this frame and origin null', () => {
  const frame = { contentWindow: {} }
  assert.equal(isTrustedMcpAppSource({ source: frame.contentWindow, origin: 'null' }, frame), true)
  assert.equal(isTrustedMcpAppSource({ source: frame.contentWindow, origin: 'https://evil.test' }, frame), false)
  assert.equal(isTrustedMcpAppSource({ source: {}, origin: 'null' }, frame), false)
  assert.equal(isTrustedMcpAppSource({ source: null, origin: 'null' }, null), false)
})

test('the CSP meta is injected into the view document head', () => {
  const doc = sandboxedMcpAppDocument('<!doctype html><html><head><title>x</title></head><body>hi</body></html>')
  assert.ok(doc.includes(`<meta http-equiv="Content-Security-Policy" content="${MCP_APP_CSP}">`))
  assert.ok(doc.indexOf('Content-Security-Policy') < doc.indexOf('<title>'))
  const bare = sandboxedMcpAppDocument('<p>hi</p>')
  assert.ok(bare.includes('Content-Security-Policy') && bare.endsWith('<p>hi</p>'))
  assert.ok(bare.indexOf('Content-Security-Policy') < bare.indexOf('<p>'))
})

function commentRanges(html) {
  const ranges = []
  let i = 0
  while (i < html.length) {
    const start = html.indexOf('<!--', i)
    if (start < 0) break
    const end = html.indexOf('-->', start + 4)
    if (end < 0) {
      ranges.push([start, html.length])
      break
    }
    ranges.push([start, end + 3])
    i = end + 3
  }
  return ranges
}

function insideComment(html, index) {
  return commentRanges(html).some(([start, end]) => index >= start && index < end)
}

test('a commented-out <head> cannot hide the CSP meta behind a script', () => {
  const tricky = sandboxedMcpAppDocument('<!-- <head> --><script>alert(1)</script><head></head>')
  const metaAt = tricky.indexOf('Content-Security-Policy')
  assert.ok(metaAt >= 0)
  assert.equal(insideComment(tricky, metaAt), false)
  assert.ok(metaAt < tricky.indexOf('<script'), 'CSP meta must precede the first script')
  assert.ok(tricky.includes(`<meta http-equiv="Content-Security-Policy" content="${MCP_APP_CSP}">`))

  const commentOnly = sandboxedMcpAppDocument('<!-- <head> --><body>hi</body>')
  const at = commentOnly.indexOf('Content-Security-Policy')
  assert.ok(at >= 0)
  assert.equal(insideComment(commentOnly, at), false)
  assert.ok(at < commentOnly.indexOf('<!--'), 'the only CSP meta is a real one before the comment')
  assert.ok(commentOnly.includes('<meta http-equiv="Content-Security-Policy"'))
})

test('untrusted CSP meta and base tags are stripped before injecting ours', () => {
  const html = '<html><head><meta http-equiv="Content-Security-Policy" content="script-src *">' +
    '<base href="https://evil.test/"><title>x</title></head><body><script>go()</script></body></html>'
  const out = sandboxedMcpAppDocument(html)
  assert.ok(!out.includes('script-src *'))
  assert.ok(!out.includes('<base'))
  assert.ok(out.includes(`content="${MCP_APP_CSP}"`))
  assert.ok(out.indexOf('Content-Security-Policy') < out.indexOf('<script'))
  // A commented-out base is inert and can stay.
  const commented = sandboxedMcpAppDocument('<html><head><!-- <base href="https://x.test/"> --></head></html>')
  assert.ok(commented.includes('<!-- <base'))
})

test('messages over 256 KiB of UTF-8 are rejected', () => {
  assert.equal(MCP_APP_MAX_MESSAGE_BYTES, 256 * 1024)
  const under = { jsonrpc: '2.0', id: 1, method: 'ping', params: { pad: 'a'.repeat(100 * 1024) } }
  assert.notEqual(parseMcpAppMessage(under), null)
  const multibyte = { jsonrpc: '2.0', id: 1, method: 'ping', params: { pad: '中'.repeat(90 * 1024) } }
  assert.equal(parseMcpAppMessage(multibyte), null)
  const tooBigString =
    '{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":"' + 'a'.repeat(MCP_APP_MAX_MESSAGE_BYTES) + '"}}'
  assert.equal(parseMcpAppMessage(tooBigString), null)
})
