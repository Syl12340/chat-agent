import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  MCP_APP_CSP,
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
  assert.ok(bare.includes('Content-Security-Policy') && bare.endsWith('<p>hi</p></body></html>'))
})
