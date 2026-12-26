import { test } from 'node:test'
import assert from 'node:assert/strict'
import { boolOf, draftOf, etaText, triOf } from '../src/components/sections/rhythmPanel.ts'

test('tri-state overrides round-trip null/true/false', () => {
  assert.equal(triOf(null), '')
  assert.equal(triOf(true), 'on')
  assert.equal(triOf(false), 'off')
  assert.equal(boolOf(''), null)
  assert.equal(boolOf('on'), true)
  assert.equal(boolOf('off'), false)
})

test('draftOf keeps inherited fields empty and copies explicit ones', () => {
  const draft = draftOf({
    session_id: 's1', revision: 3, proactive: false, quiet_start: '22:00', quiet_end: '08:00',
    max_bubbles: 2, stickers: null, voice: true, unanswered_count: 2,
  })
  assert.equal(draft.proactive, 'off')
  assert.equal(draft.max_bubbles, '2')
  assert.equal(draft.stickers, '')
  assert.equal(draft.voice, 'on')
  assert.equal(draft.quiet_start, '22:00')
  assert.equal(draft.unanswered_count, undefined)
})

test('etaText describes upcoming care in human units', () => {
  const now = Date.UTC(2026, 11, 26, 12, 0, 0)
  assert.equal(etaText(new Date(now - 60000).toISOString(), now), '已到时间')
  assert.equal(etaText(new Date(now + 10 * 60000).toISOString(), now), '约 10 分钟后')
  assert.equal(etaText(new Date(now + 2 * 3600000).toISOString(), now), '约 2.0 小时后')
  assert.equal(etaText(new Date(now + 48 * 3600000).toISOString(), now), '约 2 天后')
  assert.equal(etaText('not a date', now), '')
})
