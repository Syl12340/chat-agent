import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  clampWorkbenchWidth, getWorkbench, pinWorkbench, subscribeWorkbench, unpinWorkbench, WORKBENCH_WIDTH,
} from '../src/store/workbench.ts'

test('pinning a workbench item notifies subscribers and unpinning clears it', () => {
  let calls = 0
  const unsubscribe = subscribeWorkbench(() => { calls += 1 })
  pinWorkbench({ kind: 'jobs', key: 'jobs', title: '跨会话作业' })
  assert.equal(getWorkbench()?.kind, 'jobs')
  assert.equal(calls, 1)
  pinWorkbench({ kind: 'result', key: 'result:a', title: '草稿', roleId: 'companion', text: '正文' })
  assert.equal(getWorkbench()?.kind, 'result')
  assert.equal(calls, 2)
  unpinWorkbench()
  assert.equal(getWorkbench(), null)
  assert.equal(calls, 3)
  unpinWorkbench()
  assert.equal(calls, 3, 'unpinning when already empty is a no-op')
  unsubscribe()
  pinWorkbench({ kind: 'jobs', key: 'jobs', title: 'x' })
  assert.equal(calls, 3, 'unsubscribed listeners are not called')
  unpinWorkbench()
})

test('the pinned panel width stays inside 460–540px', () => {
  assert.equal(WORKBENCH_WIDTH.min, 460)
  assert.equal(WORKBENCH_WIDTH.max, 540)
  assert.equal(clampWorkbenchWidth(100), 460)
  assert.equal(clampWorkbenchWidth(999), 540)
  assert.equal(clampWorkbenchWidth(500), 500)
  assert.equal(clampWorkbenchWidth(Number.NaN), WORKBENCH_WIDTH.initial)
})
