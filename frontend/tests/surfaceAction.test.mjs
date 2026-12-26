import { test } from 'node:test'
import assert from 'node:assert/strict'
import { calculatorActionPayload, snapToStep } from '../src/components/calculator.ts'
import { createActionGate } from '../src/components/surfaceAction.ts'

test('apply_params carries the grid-normalized values the handle shows', () => {
  const node = {
    formula: 'linear_budget',
    sliders: [
      { label: '数量', min: 0, max: 10, step: 3, default: 5 },
      { label: '单价', unit: '元', min: 1, max: 5, step: 2, default: 2 },
    ],
  }
  const payload = calculatorActionPayload(node, [3.4, 4.9])
  assert.deepEqual(payload.values, [3, 5])
  assert.equal(payload.formula, 'linear_budget')
  assert.deepEqual(payload.labels, ['数量', '单价'])
  for (let i = 0; i < node.sliders.length; i++) {
    const slider = node.sliders[i]
    const value = payload.values[i]
    assert.equal(value, snapToStep(slider, value), 'payload value must be on the reachable grid')
    assert.ok(value >= slider.min && value <= slider.max)
  }
})

test('apply_params falls back to defaults when a value is missing', () => {
  const node = {
    formula: 'quota_matrix',
    sliders: [
      { label: 'a', min: 0, max: 10, step: 1, default: 4 },
      { label: 'b', min: 0, max: 10, step: 1, default: 2 },
      { label: 'c', min: 0, max: 10, step: 1, default: 1 },
    ],
  }
  assert.deepEqual(calculatorActionPayload(node, []).values, [4, 2, 1])
})

test('an in-flight card action ignores duplicate clicks', async () => {
  let calls = 0
  let release
  const gate = createActionGate(() => new Promise(resolve => { calls += 1; release = resolve }))
  const first = gate()
  assert.equal(await gate(), false, 'a second click while pending must be dropped')
  release()
  assert.equal(await first, true)
  assert.equal(calls, 1)
  const second = gate()
  release()
  assert.equal(await second, true)
  assert.equal(calls, 2, 'the gate re-arms after the request settles')
})
