import { test } from 'node:test'
import assert from 'node:assert/strict'
import { statusCapsule, countPendingApprovals } from '../src/components/statusCapsule.ts'
import { resolveVoiceMode, webSpeechAvailable } from '../src/components/voiceInput.ts'

test('the capsule reports the most urgent state only', () => {
  const idle = { isStreaming: false, transportPhase: 'connected', approvalPending: 0, activeJobs: 0 }
  assert.equal(statusCapsule(idle), null)

  assert.equal(statusCapsule({ ...idle, isStreaming: true }).kind, 'thinking')
  assert.equal(statusCapsule({ ...idle, activeJobs: 2 }).kind, 'running')
  assert.equal(statusCapsule({ ...idle, activeJobs: 2, isStreaming: true }).kind, 'thinking')
  assert.equal(statusCapsule({ ...idle, transportPhase: 'reconnecting', isStreaming: true }).kind, 'reconnecting')
  assert.equal(statusCapsule({ ...idle, approvalPending: 1, transportPhase: 'offline', activeJobs: 3 }).kind, 'awaiting_approval')
  assert.ok(statusCapsule({ ...idle, approvalPending: 2 }).label.includes('2 项'))
})

test('pending approvals count only approval_required tools', () => {
  const turns = [
    { steps: [{ tool: { status: 'completed' } }, { tool: { status: 'approval_required' } }] },
    { steps: [{ tool: { status: 'approval_required' } }, { tool: undefined }] },
  ]
  assert.equal(countPendingApprovals(turns), 2)
  assert.equal(countPendingApprovals(undefined), 0)
})

test('voice mode prefers the native bridge, then Web Speech, else hides', () => {
  assert.equal(resolveVoiceMode({ native: true, webSpeech: true }), 'native')
  assert.equal(resolveVoiceMode({ native: false, webSpeech: true }), 'web')
  assert.equal(resolveVoiceMode({ native: false, webSpeech: false }), 'none')
  assert.equal(webSpeechAvailable({}), false)
  assert.equal(webSpeechAvailable({ webkitSpeechRecognition: function () {} }), true)
  assert.equal(webSpeechAvailable({ SpeechRecognition: function () {} }), true)
})
