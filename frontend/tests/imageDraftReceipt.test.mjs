import { test } from 'node:test'
import assert from 'node:assert/strict'
import { ChatStore } from '../src/store/chatStore.ts'

// A receipt confirms the message that was sent, not the draft as it stands when the
// confirmation arrives. Reported defect: an image added while the previous send was
// still unconfirmed was wiped by that send's receipt.
function storeWithDraft(images, pending) {
  const memory = new Map()
  const previous = Object.getOwnPropertyDescriptor(globalThis, 'sessionStorage')
  Object.defineProperty(globalThis, 'sessionStorage', {
    configurable: true,
    value: {
      getItem: k => memory.get(k) ?? null,
      setItem: (k, v) => memory.set(k, v),
      removeItem: k => memory.delete(k),
    },
  })
  const s = new ChatStore()
  s.token = 'fixture'
  s.currentSessionId = 'alpha'
  s.draftImages = images
  s.pendingSubmission = pending
  return { s, restore: () => {
    if (previous) Object.defineProperty(globalThis, 'sessionStorage', previous)
    else delete globalThis.sessionStorage
  } }
}

const draft = (id, remoteId) => ({ id, blob: {}, url: `blob:${id}`, ...(remoteId ? { remoteId, sessionId: 'alpha' } : {}) })

test('a receipt keeps an image that was never part of the submission', () => {
  const { s, restore } = storeWithDraft([draft('local-1')], {
    session: 'alpha', request_id: 'r1', content: 'hi', mode: 'auto', phase: 'submitting',
  })
  try {
    s.applyHistory({ id: 'alpha', turns: [{ id: 'r1', content: 'hi', mode: 'auto' }], messages: [], active: false })
    assert.deepEqual(s.draftImages.map(item => item.id), ['local-1'])
  } finally {
    restore()
  }
})

test('a receipt clears only the images that were submitted with it', () => {
  const { s, restore } = storeWithDraft(
    [draft('a', 'img-a'), draft('b', 'img-b')],
    { session: 'alpha', request_id: 'r2', content: 'hi', mode: 'auto', phase: 'submitting', image_ids: ['img-a'] },
  )
  try {
    s.applyHistory({ id: 'alpha', turns: [{ id: 'r2', content: 'hi', mode: 'auto' }], messages: [], active: false })
    assert.deepEqual(s.draftImages.map(item => item.id), ['b'])
  } finally {
    restore()
  }
})

test('a receipt for a message without images leaves the draft untouched', () => {
  const { s, restore } = storeWithDraft(
    [draft('a', 'img-a')],
    { session: 'alpha', request_id: 'r3', content: 'hi', mode: 'auto', phase: 'submitting' },
  )
  try {
    s.applyHistory({ id: 'alpha', turns: [{ id: 'r3', content: 'hi', mode: 'auto' }], messages: [], active: false })
    assert.deepEqual(s.draftImages.map(item => item.id), ['a'])
  } finally {
    restore()
  }
})
