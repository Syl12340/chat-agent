// Bundles the React entries into web/dist, which is what the Go binary embeds.
// The source tree is TypeScript; nothing in web/ is hand-written React.
import esbuild from 'esbuild'
import { createHash } from 'node:crypto'
import fs from 'node:fs'
import path from 'node:path'

const here = import.meta.dirname
const root = path.resolve(here, '..')
const outdir = path.join(root, 'web', 'dist')
const check = process.argv.includes('--check')
const version = /const version = "([^"]+)"/.exec(fs.readFileSync(path.join(root, 'internal/api/server.go'), 'utf8'))?.[1]
if (!version) throw new Error('Go release version is missing')

const entries = {
  'model-thinking': path.join(here, 'src', 'entries', 'model-thinking.tsx'),
  app: path.join(here, 'src', 'entries', 'app.tsx'),
}

const result = await esbuild.build({
  absWorkingDir: here,
  entryPoints: entries,
  outdir,
  write: !check,
  bundle: true,
  format: 'esm',
  define: { __CA_RELEASE__: JSON.stringify(version) },
  external: ['/vendor/katex/katex.mjs'],
  // WebView and browser floor: the Android shell ships Chromium, the desktop PWA
  // runs whatever the user has. Both support these baselines comfortably.
  target: ['chrome100', 'safari15', 'firefox100'],
  jsx: 'automatic',
  loader: { '.module.css': 'local-css' },
  minify: true,
  sourcemap: false,
  legalComments: 'none',
  metafile: true,
  logLevel: 'warning',
})

if (check) {
  const stale = result.outputFiles.filter(file =>
    !fs.existsSync(file.path) || !fs.readFileSync(file.path).equals(file.contents)
  )
  for (const file of stale) console.error(`Frontend output missing or stale: ${path.relative(root, file.path)}`)
  if (stale.length) {
    console.error('Run npm run build in frontend/ and keep the generated files with the source.')
    process.exitCode = 1
  }
} else {
  for (const [file, info] of Object.entries(result.metafile.outputs)) {
    console.log(`${path.relative(root, path.resolve(here, file))}  ${(info.bytes / 1024).toFixed(1)} KiB`)
  }
}

// A same-version hotfix still needs a new worker and a separate atomic
// shell cache. The existing waiting-worker flow protects live drafts.
const workerPath = path.join(root, 'web', 'sw.js')
const worker = fs.readFileSync(workerPath, 'utf8')
const marker = /^const CACHE = 'chat-shell-[^']+';/m
if (!marker.test(worker)) throw new Error('Missing service worker cache key')
if (!process.exitCode) {
  const digest = createHash('sha256')
  for (const file of ['app.js', 'app.css']) digest.update(fs.readFileSync(path.join(outdir, file)))
  digest.update(fs.readFileSync(path.join(root, 'web', 'index.html'), 'utf8').replaceAll('\r\n', '\n'))
  digest.update(worker.replace(marker, '').replaceAll('\r\n', '\n'))
  const key = `chat-shell-${version}.${digest.digest('hex').slice(0, 16)}`
  const next = worker.replace(marker, `const CACHE = '${key}';`)
  if (check && next !== worker) throw new Error('Stale web/sw.js cache key. Run npm run build in frontend/.')
  if (next !== worker) fs.writeFileSync(workerPath, next)
  if (check) console.log('Frontend outputs and shell cache key match a clean build.')
}
