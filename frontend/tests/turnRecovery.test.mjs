import { test } from 'node:test'
import assert from 'node:assert/strict'
import { ChatStore } from '../src/store/chatStore.ts'

test('drafts follow their session, retry reconciles receipt before unblocking', async () => {
  const memory = new Map()
  const previous = Object.getOwnPropertyDescriptor(globalThis, 'sessionStorage')
  Object.defineProperty(globalThis, 'sessionStorage', { configurable: true, value: {
    getItem: k => memory.get(k) ?? null, setItem: (k, v) => memory.set(k, v), removeItem: k => memory.delete(k),
  } })
  const s = new ChatStore()
  try {
    s.token = 'fixture'
    s.offline = false
    const ids = []
    let accepted = false
    s.client.json = async (path, init) => {
      if (path.includes('/messages')) return { id: path.split('/')[3], messages: [], turns: [], active: false }
      if (path.endsWith('/turns') && init?.method === 'POST') {
        ids.push(JSON.parse(init.body).request_id)
        if (ids.length % 2) throw new Error('offline')
        throw Object.assign(new Error('invalid'), { status: 400 })
      }
      if (path.includes('/turns/')) {
        if (accepted) return { id: ids.at(-1) }
        throw Object.assign(new Error('missing'), { status: 404 })
      }
      return []
    }
    await s.selectSession('alpha')
    s.setDraftText('only in alpha')
    await s.selectSession('beta')
    assert.equal(s.getSnapshot().draftText, '')
    await s.selectSession('alpha')
    assert.equal(s.getSnapshot().draftText, 'only in alpha')
    await s.sendTurn()
    await s.refreshHistory()
    assert.equal(s.getSnapshot().pendingSubmission.phase, 'uncertain')
    await s.retryPendingSubmission()
    assert.equal(ids[0], ids[1])
    assert.equal(s.getSnapshot().pendingSubmission.phase, 'rejected')
    s.dismissRejectedSubmissionToDraft()
    assert.equal(s.getSnapshot().draftText, 'only in alpha')
    await s.sendTurn()
    accepted = true
    s.setDraftText('next')
    await s.retryPendingSubmission()
    assert.equal(s.getSnapshot().pendingSubmission, null)
    assert.equal(s.getSnapshot().draftText, 'next')
  } finally {
    s.logout(false)
    if (previous) Object.defineProperty(globalThis, 'sessionStorage', previous)
    else delete globalThis.sessionStorage
  }
  assert.equal(s.getSnapshot().draftText, '')
})

test('one tool and one correction stay in order while the next segment streams', () => {
  const s = new ChatStore()
  s.history = {
    id: 'sid', active: true,
    messages: [
      { id: 'q', role: 'user', content: 'read' },
      { id: 'a', role: 'assistant', content: 'starting', tool_calls: [{ id: 'c', function: { name: 'read' } }] },
      { id: 'r', role: 'tool', tool_call_id: 'c', content: 'ok' },
      { id: 'm', role: 'user', origin: 'supplement', content: 'only page one' },
    ],
    turns: [
      { id: 't', batch_id: 't', status: 'running', start_index: 0, content: 'read', text: 'startinganswer',
        tools: [{ id: 'c', name: 'read', status: 'completed', output: 'ok' }] },
      { id: 's', batch_id: 't', status: 'supplement', supplement_id: 'm', content: 'only page one' },
    ],
  }
  const { turns } = s.getSnapshot()
  assert.deepEqual(turns.map(m => m.text), ['read', 'starting', 'only page one', 'answer'])
  assert.equal(turns.flatMap(m => m.steps || []).filter(step => step.kind === 'tool').length, 1)
  assert.equal(new Set(turns.map(m => m.key)).size, turns.length)
  assert.deepEqual(turns.filter(m => m.isStreaming).map(m => m.text), ['answer'])
})
