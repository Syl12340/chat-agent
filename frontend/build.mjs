// Bundles the React entries into web/dist, which is what the Go binary embeds.
// The source tree is TypeScript; nothing in web/ is hand-written React.
import esbuild from 'esbuild'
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
  } else {
    console.log('Frontend outputs match a clean build.')
  }
} else {
  for (const [file, info] of Object.entries(result.metafile.outputs)) {
    console.log(`${path.relative(root, path.resolve(here, file))}  ${(info.bytes / 1024).toFixed(1)} KiB`)
  }
}
