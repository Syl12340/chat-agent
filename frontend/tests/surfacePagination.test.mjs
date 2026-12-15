import { test } from 'node:test'
import assert from 'node:assert/strict'
import { ChatStore } from '../src/store/chatStore.ts'

const all = Array.from({ length: 33 }, (_, i) => ({
  id: 'c' + i,
  revision: 1,
  created_at: `2026-12-10T12:00:${String(50 - i).padStart(2, '0')}Z`,
  view: { id: 'c' + i, version: 2, surface: 'strip', turn_id: 'earlier' + i, root: { type: 'follow_up_strip', actions: [] } },
}))

// Reported defect: after loading an earlier page (33 cards), a task settlement
// refreshed the first page and dropped the cards whose turn is no longer in the
// transcript window. Plain refreshes must keep the already loaded page.
test('a plain first-page refresh keeps cards loaded from an earlier page', async () => {
  const s = new ChatStore()
  s.token = 'fixture'
  s.currentSessionId = 's0'
  s.history = { id: 's0', turns: [], messages: [] }
  s.client.json = async url => {
    if (String(url).includes('before=')) return { items: all.slice(32) }
    return { items: all.slice(0, 32), next: 'c31' }
  }
  await s.refreshSurfaces('s0')
  assert.equal(s.getSnapshot().surfaces.length, 32)
  await s.refreshSurfaces('s0', true)
  assert.equal(s.getSnapshot().surfaces.length, 33)
  await s.refreshSurfaces('s0')
  assert.equal(s.getSnapshot().surfaces.length, 33)
  assert.ok(s.getSnapshot().surfaces.some(item => item.id === 'c32'))
})
