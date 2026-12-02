import { spawnSync } from 'node:child_process'
import { mkdirSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('../', import.meta.url))
const output = process.argv[2]
  ? resolve(process.argv[2])
  : resolve(root, 'bin/chat-agent-linux-amd64')

function run(command, args, env = process.env) {
  const result = spawnSync(command, args, { cwd: root, env, stdio: 'inherit' })
  if (result.error) console.error(result.error.message)
  if (result.status !== 0) process.exit(result.status ?? 1)
}

// This is the same byte-for-byte validation as frontend's npm run check.
run(process.execPath, [resolve(root, 'frontend/build.mjs'), '--check'])
mkdirSync(dirname(output), { recursive: true })
run('go', ['build', '-trimpath', '-ldflags', '-s -w', '-o', output, './cmd/server'], {
  ...process.env,
  GOOS: 'linux',
  GOARCH: 'amd64',
  CGO_ENABLED: '0',
})
