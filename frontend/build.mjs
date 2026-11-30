// Bundles the React entries into web/dist, which is what the Go binary embeds.
// The source tree is TypeScript; nothing in web/ is hand-written React.
import esbuild from 'esbuild'
import fs from 'node:fs'
import path from 'node:path'

const here = import.meta.dirname
const root = path.resolve(here, '..')
const outdir = path.join(root, 'web', 'dist')
const check = process.argv.includes('--check')

const entries = {
  'model-thinking': path.join(here, 'src', 'entries', 'model-thinking.tsx'),
}

/** Newest mtime under a directory, used by --check to tell a stale bundle from a fresh one. */
function newest(directory) {
  let latest = 0
  for (const entry of fs.readdirSync(directory, { withFileTypes: true })) {
    const full = path.join(directory, entry.name)
    if (entry.isDirectory()) latest = Math.max(latest, newest(full))
    else latest = Math.max(latest, fs.statSync(full).mtimeMs)
  }
  return latest
}

if (check) {
  // A published UI must never be an older bundle than its source. The gate fails
  // loudly instead of shipping whatever happens to be sitting in web/dist.
  const sourceTime = newest(path.join(here, 'src'))
  const outputs = Object.keys(entries).flatMap(name => [path.join(outdir, `${name}.js`), path.join(outdir, `${name}.css`)])
  const missing = outputs.filter(file => !fs.existsSync(file))
  if (missing.length) {
    console.error(`frontend: missing bundle output:\n  ${missing.join('\n  ')}\nRun "npm run build" in frontend/.`)
    process.exit(1)
  }
  const stale = outputs.filter(file => fs.statSync(file).mtimeMs < sourceTime)
  if (stale.length) {
    console.error(`frontend: bundle older than source:\n  ${stale.join('\n  ')}\nRun "npm run build" in frontend/.`)
    process.exit(1)
  }
  console.log('frontend: bundle is current')
  process.exit(0)
}

const result = await esbuild.build({
  entryPoints: entries,
  outdir,
  bundle: true,
  format: 'esm',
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

for (const [file, info] of Object.entries(result.metafile.outputs)) {
  console.log(`${path.relative(root, file)}  ${(info.bytes / 1024).toFixed(1)} KiB`)
}
