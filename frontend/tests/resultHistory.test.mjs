import { test } from 'node:test'
import assert from 'node:assert/strict'
import { pushResultHistory, undoResultHistory, RESULT_HISTORY_LIMIT } from '../src/components/resultHistory.ts'
import { exportFilename, markdownAsHtml } from '../src/components/resultExport.ts'

test('the version stack keeps at most twenty steps and undoes in order', () => {
  let history = []
  for (let i = 0; i < 25; i++) history = pushResultHistory(history, `v${i}`)
  assert.equal(history.length, RESULT_HISTORY_LIMIT)
  assert.equal(history[0], 'v5')
  assert.equal(history[history.length - 1], 'v24')
  const first = undoResultHistory(history)
  assert.equal(first.body, 'v24')
  assert.equal(first.history.length, 19)
  assert.deepEqual(undoResultHistory([]), { body: null, history: [] })
  // Pushing the same previous body twice (e.g. a repeated render) is a no-op.
  assert.equal(pushResultHistory(['a'], 'a').length, 1)
})

test('export names and standalone HTML escape the document title and content', () => {
  assert.equal(exportFilename('作业 摘要.md', 'md'), '作业 摘要.md')
  assert.equal(exportFilename('a/b:c', 'html'), 'a_b_c.html')
  assert.equal(exportFilename('', 'md'), '导出文档.md')
  const html = markdownAsHtml('<script>alert(1)</script>', '# 标题\n<script>boom</script>')
  assert.ok(html.includes('&lt;script&gt;alert(1)&lt;/script&gt;'))
  assert.ok(html.includes('&lt;script&gt;boom&lt;/script&gt;'))
  assert.ok(!html.includes('<script>alert'))
  assert.ok(html.includes('<article>'))
})
