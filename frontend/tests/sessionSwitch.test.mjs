import { test } from 'node:test'
import assert from 'node:assert/strict'
import { ChatStore } from '../src/store/chatStore.ts'

// Reported defect: a 503 on the next conversation left the current one on screen with
// no poller at all, so it silently stopped refreshing for as long as the page stayed
// open. The poller is stopped before the request, so a failure has to restart it.
function activeStore() {
  const s = new ChatStore()
  s.token = 'fixture'
  s.offline = false
  s.currentSessionId = 'alpha'
  s.history = { id: 'alpha', active: true, messages: [], turns: [] }
  return s
}

test('a failed session switch resumes refreshing the conversation still on screen', async () => {
  const s = activeStore()
  s.client.json = async () => {
    throw Object.assign(new Error('服务暂时不可用'), { status: 503 })
  }
  try {
    await s.selectSession('beta')
    assert.equal(s.getSnapshot().currentSessionId, 'alpha')
    assert.notEqual(s.pollTimer, null, 'the previous conversation stopped refreshing')
  } finally {
    if (s.pollTimer) clearTimeout(s.pollTimer)
    s.logout(false)
  }
})

test('a failed new conversation keeps the current one refreshing', async () => {
  const s = activeStore()
  s.client.json = async () => {
    throw Object.assign(new Error('创建失败'), { status: 503 })
  }
  try {
    await s.newChat()
    assert.equal(s.getSnapshot().currentSessionId, 'alpha')
    assert.notEqual(s.pollTimer, null, 'the current conversation stopped refreshing')
  } finally {
    if (s.pollTimer) clearTimeout(s.pollTimer)
    s.logout(false)
  }
})

test('a successful switch polls the conversation it actually opened', async () => {
  const s = activeStore()
  s.client.json = async () => ({ id: 'beta', role_id: 'companion', active: true, messages: [], turns: [] })
  try {
    await s.selectSession('beta')
    assert.equal(s.getSnapshot().currentSessionId, 'beta')
    assert.notEqual(s.pollTimer, null)
  } finally {
    if (s.pollTimer) clearTimeout(s.pollTimer)
    s.logout(false)
  }
})
