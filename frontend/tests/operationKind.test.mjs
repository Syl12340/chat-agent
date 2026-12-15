import { test } from 'node:test'
import assert from 'node:assert/strict'
import { operationKind } from '../src/store/chatStore.ts'

// Tool rows, the waiting bar and the workspace list must all open the same job detail.
// The service names local jobs local_job; local_job_status is only its read alias.
test('every entry point maps to one operation kind', () => {
  assert.equal(operationKind('workspace_env'), 'workspace_shell')
  assert.equal(operationKind('workspace_shell'), 'workspace_shell')
  assert.equal(operationKind('web_script'), 'web_script')
  assert.equal(operationKind('local_job_status'), 'local_job')
  assert.equal(operationKind('local_job'), 'local_job')
  assert.equal(operationKind('something_else'), '')
})
