import { test } from 'node:test'
import assert from 'node:assert/strict'
import { calculate, snapToStep } from '../src/components/calculator.ts'

const slider = (over) => ({ label: '数量', min: 0, max: 10, step: 1, default: 5, ...over })

// The reported defect: the handle rested on 6 while the label and the total both said
// 5, because the default was off the step grid and only the browser quantised it.
test('a default off the step grid is snapped to the handle position', () => {
  const grid = slider({ min: 0, max: 10, step: 3, default: 5 })
  const snapped = snapToStep(grid, grid.default)
  assert.equal(snapped, 6)
  assert.equal(calculate(undefined, [snapped, 2]), 12)
})

test('snapping keeps a value already on the grid and clamps outside it', () => {
  assert.equal(snapToStep(slider({}), 5), 5)
  assert.equal(snapToStep(slider({ min: 2, max: 8, step: 2 }), 1), 2)
  assert.equal(snapToStep(slider({ min: 2, max: 8, step: 2 }), 99), 8)
})

test('fractional steps keep their own precision instead of a float tail', () => {
  const tenths = slider({ min: 0, max: 1, step: 0.1, default: 0.3 })
  assert.equal(snapToStep(tenths, 0.30000000000000004), 0.3)
  assert.equal(snapToStep(tenths, 0.55), 0.6)
})

test('a zero step falls back to whole units rather than dividing by zero', () => {
  assert.equal(snapToStep(slider({ step: 0 }), 4.4), 4)
})

// The reported defect: min 0, max 10, step 6, default 10. The browser handle can only
// reach 0 and 6; snapping the value to max said 10 while the handle sat on 6, and the
// result (20) used 10. Clamp the grid index, not the value.
test('a max off the step grid snaps to the last reachable step, not to max', () => {
  const grid = slider({ min: 0, max: 10, step: 6, default: 10 })
  assert.equal(snapToStep(grid, grid.default), 6)
  assert.equal(snapToStep(grid, 10), 6)
  assert.equal(snapToStep(grid, 6), 6)
  assert.equal(snapToStep(grid, 0), 0)
  assert.equal(snapToStep(grid, -5), 0)
  assert.equal(calculate(undefined, [snapToStep(grid, grid.default), 2]), 12)
})

test('a fractional min keeps the grid anchored at min', () => {
  const grid = slider({ min: 0.05, max: 0.35, step: 0.1, default: 0.35 })
  assert.equal(snapToStep(grid, 0.35), 0.35)
  assert.equal(snapToStep(grid, 0.25), 0.25)
  assert.equal(snapToStep(grid, 0.05), 0.05)
})

test('the three formulas stay distinct', () => {
  assert.equal(calculate(undefined, [6, 5]), 30)
  assert.equal(calculate('quota_matrix', [6, 5, 3]), 27)
  // Compounding lands on 121.00000000000001; the card rounds for display, so compare
  // at the precision it actually shows.
  assert.equal(calculate('compound_growth', [100, 10, 2]).toFixed(2), '121.00')
})
