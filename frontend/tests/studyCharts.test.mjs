import { test } from 'node:test'
import assert from 'node:assert/strict'
import { forecastPreset, masteryPreset } from '../src/components/sections/studyCharts.ts'

test('masteryPreset splits mastered and learning cards', () => {
  const chart = masteryPreset({ total: 10, due: 2, today_due: 3, mastered: 4, mastery: 0.4, items: [] })
  assert.equal(chart?.type, 'chart.bar')
  assert.deepEqual(chart.props.categories, ['已掌握', '复习中'])
  assert.deepEqual(chart.props.series, [{ name: '卡片数', values: [4, 6] }])
  assert.equal(masteryPreset({ total: 0, due: 0, today_due: 0, mastered: 0, mastery: 0, items: [] }), null)
})

test('forecastPreset buckets the next seven local days and folds overdue into day 0', () => {
  const now = new Date(2026, 11, 26, 12, 0, 0)
  const at = (day, hour = 9) => new Date(2026, 11, day, hour, 0, 0).toISOString()
  const items = [
    { id: 'a', state: { due_at: at(20, 9), stability: 1 } }, // overdue -> day 0
    { id: 'b', state: { due_at: at(26, 18), stability: 1 } }, // today
    { id: 'c', state: { due_at: at(28, 8), stability: 1 } }, // +2
    { id: 'd', state: { due_at: new Date(2027, 0, 10, 8).toISOString(), stability: 1 } }, // +15, outside window
  ]
  const chart = forecastPreset(items, now)
  assert.equal(chart?.type, 'chart.line')
  const points = chart.props.source.series[0].points
  assert.deepEqual(points, [{ x: 0, y: 2 }, { x: 1, y: 0 }, { x: 2, y: 1 }, { x: 3, y: 0 }, { x: 4, y: 0 }, { x: 5, y: 0 }, { x: 6, y: 0 }])
  assert.equal(forecastPreset([], now), null)
  assert.equal(forecastPreset([{ id: 'bad', state: { due_at: 'not a date', stability: 1 } }], now), null)
})
