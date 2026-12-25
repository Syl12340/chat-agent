import { test } from 'node:test'
import assert from 'node:assert/strict'
import { collectJobs } from '../src/components/jobBoard.ts'

test('job board keeps session identity, shows live jobs first and preserves partial results', async () => {
  const shared = { kind: 'workspace_shell', id: 'same' }
  const pages = {
    a: [{ ...shared, status: 'succeeded', updated: '2026-12-24T04:00:00Z' }],
    b: [{ ...shared, status: 'running', updated: '2026-12-23T04:00:00Z' }, { id: '', status: 'unavailable' }],
  }
  const result = await collectJobs(['a', 'b', 'c', 'd'], async id => {
    if (pages[id]) return pages[id]
    throw { status: id === 'c' ? 404 : 503 }
  }, new AbortController().signal)
  assert.deepEqual(result.rows.map(job => job.session), ['b', 'a'])
  assert.equal(result.unavailable, 2)
})
