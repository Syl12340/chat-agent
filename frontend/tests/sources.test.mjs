import test from 'node:test'
import assert from 'node:assert/strict'
import { collectSources, sourceURL } from '../src/store/sources.ts'
import { SSEClient, createSSEParser, createTransportState } from '../src/store/sseClient.ts'
import { extractApprovalTarget, TOOL_LABELS } from '../src/components/toolMeta.ts'

test('source observations preserve revisions and distinguish snippets from fetched text', () => {
  const tools = [
    { id: '1', name: 'web_search', output: JSON.stringify({ results: [{ title: 'A', url: 'https://example.com/', snippet: 'search only' }] }) },
    ...[1, 2].map(revision => ({
      id: `f${revision}`,
      name: 'web_fetch',
      output: JSON.stringify({ citation: `p1@${revision}`, page: { url: 'https://example.com/', content: `version ${revision}`, page_id: 'p1', revision } }),
    })),
    { id: 'e1', name: 'web_open', error: 'failed', output: JSON.stringify({ url: 'https://invalid.example', excerpt: 'not valid' }) },
    { id: 's1', name: 'workspace_shell', output: JSON.stringify({ url: 'https://invalid.example', content: 'not a source' }) },
  ]
  const entries = collectSources(tools)
  assert.equal(entries.length, 3)
  assert.equal(entries[0]?.kind, 'search')
  assert.equal(entries[1]?.citation, 'p1@1')
  assert.equal(entries[2]?.text, 'version 2')
})

test('untrusted links cannot become script URLs or credential-bearing navigation', () => {
  for (const url of ['javascript:alert(1)', 'data:text/html,x', 'https://user:secret@example.com', '/relative']) {
    assert.equal(sourceURL(url), '')
  }
  assert.equal(sourceURL('https://example.com/a'), 'https://example.com/a')
})

test('SSE parser decodes probe.Agent events across arbitrary chunk boundaries', () => {
  const events = []
  const parser = createSSEParser(ev => events.push(ev))
  parser.push('event: text_delta\ndata: {"text":"你')
  parser.push('好"}\n\nevent: tool_start\ndata: {"id":"t1","name":"server_status"}\n\n')
  parser.push('event: done\ndata: {"ok":true}\n\n')
  parser.finish()
  assert.equal(events.length, 3)
  assert.equal(events[0].type, 'text_delta')
  assert.equal(events[0].data.text, '你好')
  assert.equal(events[1].type, 'tool_start')
  assert.equal(events[1].data.name, 'server_status')
  assert.equal(events[2].type, 'done')
})

test('role read signal reaches fetch and cancellation during renewal has no auth side effect', async t => {
  const controller = new AbortController()
  let unauthorized = 0
  const transport = createTransportState()
  const fetch = t.mock.method(globalThis, 'fetch', async (_path, init) => {
    assert.equal(init.signal, controller.signal)
    return new Response('{}', { status: 401 })
  })
  const client = new SSEClient({
    getToken: () => 'fixture',
    getTransport: () => transport,
    onRenewToken: async () => {
      controller.abort()
      throw new Error('renewal failed after the view closed')
    },
    onUnauthorized: () => unauthorized++,
  })
  await assert.rejects(client.json('/api/roles/fixture', { signal: controller.signal }), { name: 'AbortError' })
  assert.equal(fetch.mock.calls.length, 1)
  assert.equal(unauthorized, 0)
})

test('tool metadata preserves Chinese labels and extracts approval targets', () => {
  assert.equal(TOOL_LABELS.server_status, '服务器体检')
  assert.equal(TOOL_LABELS.workspace_list, '查看工作区')
  const target = extractApprovalTarget(JSON.stringify({ command: 'ls -la', cwd: '/srv/app' }))
  assert.equal(target?.kind, '执行命令')
  assert.match(target?.value || '', /ls -la/)
})
