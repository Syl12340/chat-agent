import { test } from 'node:test'
import assert from 'node:assert/strict'
import { detachedSurfaces } from '../src/components/surfaceAttachment.ts'

const surface = (id, turnID) => ({ id, revision: 1, created_at: '', view: { turn_id: turnID } })

// The reported defect: 33 cards were loaded but only 32 were drawn, because the oldest
// card's turn had already scrolled out of the transcript window.
test('a card outlives the turn window that no longer holds its turn', () => {
  const turns = Array.from({ length: 32 }, (_, i) => ({ turnId: `t${i}` }))
  const surfaces = [
    ...Array.from({ length: 32 }, (_, i) => surface(`c${i}`, `t${i}`)),
    surface('c-oldest', 't-gone'),
  ]
  const detached = detachedSurfaces(turns, surfaces)
  assert.deepEqual(detached.map(item => item.id), ['c-oldest'])
  assert.equal(surfaces.length - detached.length, 32)
})

test('session panels without a turn stay detached and attached cards stay put', () => {
  const turns = [{ turnId: 't1' }, { turnId: 't2' }]
  const surfaces = [surface('pinned', undefined), surface('inline', 't1'), surface('inline2', 't2')]
  assert.deepEqual(detachedSurfaces(turns, surfaces).map(item => item.id), ['pinned'])
})

test('every card is reachable when no turn window is loaded', () => {
  const surfaces = [surface('a', 't1'), surface('b', 't2'), surface('p', undefined)]
  assert.equal(detachedSurfaces([], surfaces).length, 3)
})

test('a repeated surface id is drawn once, at its highest revision', () => {
  const older = { id: 'dup', revision: 1, created_at: '2026-01-01T00:00:00Z', view: { turn_id: 'gone' } }
  const newer = { id: 'dup', revision: 3, created_at: '2026-01-01T00:00:00Z', view: { turn_id: 'gone' } }
  const detached = detachedSurfaces([], [older, newer])
  assert.equal(detached.length, 1)
  assert.equal(detached[0].revision, 3)
})

test('detached cards come out in a deterministic order whatever the input order is', () => {
  const surfaces = [
    { id: 'b', revision: 1, created_at: '2026-01-02T00:00:00Z', view: {} },
    { id: 'a', revision: 1, created_at: '2026-01-01T00:00:00Z', view: {} },
    { id: 'c', revision: 1, created_at: '2026-01-02T00:00:00Z', view: {} },
  ]
  assert.deepEqual(detachedSurfaces([], surfaces).map(item => item.id), ['b', 'c', 'a'])
  assert.deepEqual(detachedSurfaces([], [...surfaces].reverse()).map(item => item.id), ['b', 'c', 'a'])
})
