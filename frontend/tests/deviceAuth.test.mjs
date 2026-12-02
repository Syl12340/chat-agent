import assert from 'node:assert/strict'
import test from 'node:test'
import { resolveDeviceIdentity, verifyDeviceIdentity } from '../src/store/deviceAuth.ts'

test('Android reuses a registered legacy fingerprint and signs only its own challenge', async t => {
  const server = 'a'.repeat(64)
  const legacy = 'b'.repeat(64)
  const current = 'c'.repeat(64)
  const expiry = '2026-12-03T12:00:00Z'
  let requestedDevice
  let remembered
  let challengeDevice = current
  let signatures = 0
  t.mock.getter(globalThis, 'navigator', () => ({ userAgent: 'ChatAgentAndroid/1' }))
  const window = { ChatAndroidDevice: {
    candidates: async id => {
      assert.equal(id, server)
      return { candidates: [current, legacy, current] }
    },
    identity: async (id, device) => {
      requestedDevice = device
      return { device_id: device || current, public_key: 'fixture', slot_id: 'd'.repeat(64) }
    },
    sign: async () => { signatures++; return { signature: 'fixture' } },
    remember: async (id, device) => { remembered = [id, device] },
  } }
  Object.defineProperty(globalThis, 'window', { value: window, configurable: true })
  t.after(() => { delete globalThis.window })
  t.mock.method(globalThis, 'fetch', async (path, request) => {
    const body = JSON.parse(request.body)
    if (path === '/api/device/resolve') {
      if (body.candidates.length) assert.deepEqual(body.candidates, [current, legacy])
      return Response.json({ server_id: server, device_id: body.candidates.length ? legacy : '' })
    }
    if (path === '/api/device/challenge') {
      assert.equal(body.device_id, legacy)
      const payload = btoa(['chat-agent-device-v1', server, challengeDevice, 'challenge', 'nonce', expiry].join('\n'))
      return Response.json({ server_id: server, challenge_id: 'challenge', payload, expires_at: expiry })
    }
    assert.equal(path, '/api/device/verify')
    assert.equal(body.device_id, legacy)
    assert.equal(body.slot_id, 'd'.repeat(64))
    return Response.json({ server_id: server, device: { id: legacy }, token: 'dvc1_fixture' })
  })
  const identity = await resolveDeviceIdentity()
  assert.equal(requestedDevice, legacy)
  await assert.rejects(verifyDeviceIdentity(identity), /服务器身份请求格式无效/)
  assert.equal(signatures, 0)
  challengeDevice = legacy
  assert.equal(await verifyDeviceIdentity(identity), 'dvc1_fixture')
  assert.equal(signatures, 1)
  assert.deepEqual(remembered, [server, legacy])
})
