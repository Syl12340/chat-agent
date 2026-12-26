import { test } from 'node:test'
import assert from 'node:assert/strict'
import { appendJobPage, inFlight, jobBoardUrl } from '../src/components/jobBoard.ts'

test('the job board URL asks the server for one filtered page', () => {
  assert.equal(jobBoardUrl(false), '/api/jobs?limit=20')
  assert.equal(jobBoardUrl(true, 'abc', 50), '/api/jobs?limit=50&active=1&cursor=abc')
})

test('appending a page keeps source identity and drops jobs already shown', () => {
  const first = [
    { id: 'a', kind: 'workspace_shell', status: 'running', session: 's1' },
    { id: 'b', kind: 'web_script', status: 'succeeded', session: 's1' },
  ]
  const merged = appendJobPage(first, {
    items: [
      { id: 'b', kind: 'web_script', status: 'succeeded', session: 's1' },
      { id: 'b', kind: 'web_script', status: 'succeeded', session: 's2' },
      { id: 'c', kind: 'local_job', status: 'queued', session: 's2' },
    ],
    next: 'more',
  })
  assert.deepEqual(merged.map(job => `${job.session}/${job.id}`), ['s1/a', 's1/b', 's2/b', 's2/c'])
  assert.equal(inFlight('queued'), true)
  assert.equal(inFlight('timed_out'), false)
})
