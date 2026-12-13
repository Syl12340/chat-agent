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
