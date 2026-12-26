import { test } from 'node:test'
import assert from 'node:assert/strict'
import { ChatStore } from '../src/store/chatStore.ts'

// A shell update must not reload over unsent work. The guard has to see drafts in other
// sessions, not only the composer currently on screen.
test('a reload is blocked while another session still holds a text draft', () => {
  const s = new ChatStore()
  assert.equal(s.hasUnsavedWork(), false)
  s.sessionDrafts.set('other', '还没发的 11 个字')
  assert.equal(s.hasUnsavedWork(), true)
  s.sessionDrafts.delete('other')
  assert.equal(s.hasUnsavedWork(), false)
})

test('parked images, uploads and pending submissions also block a reload', () => {
  const s = new ChatStore()
  s.parkedImages.set('other', [{ id: 'i', url: 'blob:x' }])
  assert.equal(s.hasUnsavedWork(), true)
  s.parkedImages.clear()
  s.imageBusy = true
  assert.equal(s.hasUnsavedWork(), true)
  s.imageBusy = false
  s.pendingSubmission = { phase: 'uncertain' }
  assert.equal(s.hasUnsavedWork(), true)
  s.pendingSubmission = null
  s.draftText = '   '
  assert.equal(s.hasUnsavedWork(), false, 'whitespace alone is not a draft')
  s.draftText = 'x'
  assert.equal(s.hasUnsavedWork(), true)
  s.draftText = ''
  s.draftImages = [{ id: 'local', url: 'blob:y' }]
  assert.equal(s.hasUnsavedWork(), true)
})

// The result editor's uncommitted Markdown lives only in the page. It registers
// an edit transaction so a new service worker (another tab clicked refresh)
// cannot reload the editor away before the save is confirmed.
test('a registered edit transaction blocks reloads until it ends', () => {
  const s = new ChatStore()
  const first = s.beginEdit()
  assert.equal(s.hasUnsavedWork(), true)
  const second = s.beginEdit()
  s.endEdit(first)
  assert.equal(s.hasUnsavedWork(), true, 'another editor still holds an edit')
  assert.equal(s.hasPendingEdits(), true)
  s.endEdit(first)
  assert.equal(s.hasUnsavedWork(), true, 'ending twice is harmless')
  s.endEdit(second)
  assert.equal(s.hasUnsavedWork(), false)
  assert.equal(s.hasPendingEdits(), false)
})
