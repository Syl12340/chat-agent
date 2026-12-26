import { test } from 'node:test'
import assert from 'node:assert/strict'
import { SHELL_WORKER_BUSY_TEXT, shellErrorText } from '../src/components/shellErrors.ts'

test('shell worker busy 503 text maps to a clear retry message', () => {
  assert.equal(SHELL_WORKER_BUSY_TEXT, '沙箱正在执行其他命令，请稍候重试')
  assert.equal(shellErrorText('shell worker is busy'), SHELL_WORKER_BUSY_TEXT)
  assert.equal(shellErrorText('Shell Worker Is Busy'), SHELL_WORKER_BUSY_TEXT)
  assert.equal(shellErrorText('shell worker is busy\n'), SHELL_WORKER_BUSY_TEXT)
  assert.equal(shellErrorText('something else'), 'something else')
  assert.equal(shellErrorText(undefined), '')
  assert.equal(shellErrorText(null), '')
})
