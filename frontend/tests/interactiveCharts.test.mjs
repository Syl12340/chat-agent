import { test } from 'node:test'
import assert from 'node:assert/strict'
import { clampControl, displayLabel, flowGraph } from '../src/components/chartModel.ts'

test('a NaN slider value is ignored instead of poisoning the chart', () => {
  assert.equal(clampControl(Number.NaN, 0, 10), undefined)
  assert.equal(clampControl(Number.POSITIVE_INFINITY, 0, 10), undefined)
  assert.equal(clampControl(0.5, 0, 10), 0.5)
  assert.equal(clampControl(99, 0, 10), 10)
  assert.equal(clampControl(-3, 0, 10), 0)
})

test('two flow ids sharing their first 120 characters are still distinct nodes', () => {
  const prefix = 'n'.repeat(130)
  const a = prefix + 'a'
  const b = prefix + 'b'
  const graph = flowGraph({
    nodes: [{ id: a, label: 'A' }, { id: b, label: 'B' }],
    edges: [{ from: a, to: b, label: 'next' }],
  })
  assert.ok(graph)
  assert.deepEqual(graph.map(node => node.id), [a, b])
  assert.deepEqual(graph[0].links, [{ to: 'B', label: 'next' }])
})

test('a duplicate raw node id is still rejected', () => {
  assert.equal(flowGraph({ nodes: [{ id: 'a', label: 'A' }, { id: 'a ', label: 'B' }], edges: [] }), null)
})

test('node titles are shortened for display while identity stays raw', () => {
  const id = 'i'.repeat(200)
  assert.equal(displayLabel(id).length, 120)
  const graph = flowGraph({ nodes: [{ id, label: 'i'.repeat(200) }], edges: [] })
  assert.ok(graph)
  assert.equal(graph[0].id, id)
  assert.equal(graph[0].title.length, 120)
})
