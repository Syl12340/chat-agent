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
  assert.equal(s.getSnapshot().moreSurfaces, false)
  // An authoritative refresh sees a deletion made by another device.
  s.client.json = async () => ({ items: all.slice(0, 32) })
  await s.refreshSurfaces('s0')
  assert.equal(s.getSnapshot().surfaces.length, 32)
})

test('a confirmed delete wins against a late page even when refresh fails', async () => {
  const s = new ChatStore()
  s.token = 'fixture'
  s.currentSessionId = 's0'
  s.client.json = async url => String(url).includes('before=')
    ? { items: all.slice(32) } : { items: all.slice(0, 32), next: 'c31' }
  await s.refreshSurfaces('s0')
  await s.refreshSurfaces('s0', true)
  let release
  s.client.json = () => new Promise(resolve => { release = resolve })
  const late = s.refreshSurfaces('s0')
  s.client.json = async (_url, options) => {
    if (options?.method === 'DELETE') return { ok: true }
    throw Error('offline')
  }
  await s.deleteSurface('c32', 1)
  release({ items: all })
  await late
  assert.equal(s.getSnapshot().surfaces.length, 32)
  assert.ok(!s.getSnapshot().surfaces.some(item => item.id === 'c32'))
})
