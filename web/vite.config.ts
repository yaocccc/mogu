import { availableParallelism } from 'node:os'
import { createHash } from 'node:crypto'
import { execFileSync } from 'node:child_process'
import { readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { gzipSync } from 'node:zlib'
import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vitest/config'
import { withPalettes } from './src/styles/palettes.ts'
import vue from '@vitejs/plugin-vue'
import tailwindcss from '@tailwindcss/vite'
import pkg from './package.json' with { type: 'json' }

// Only public build identity belongs in the bundle. Source archives and
// machines without Git still build with the project's package version.
function webBuild(): string {
  try {
    const git = (...args: string[]) => execFileSync('git', ['--no-optional-locks', ...args], {
      cwd: fileURLToPath(new URL('.', import.meta.url)), encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'],
    }).trim()
    const revision = git('rev-parse', '--verify', 'HEAD')
    if (/^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(revision)) {
      const dirty = git('status', '--porcelain', '--', '.') ? '-dirty' : ''
      return pkg.version + ' · ' + revision.slice(0, 12) + dirty
    }
  } catch { /* Git metadata is optional. */ }
  return pkg.version
}

// Leave CPU for the desktop: use about half of the CPUs this process may run
// on. MOGU_CPUS=<n> sets the exact budget (callers that already restricted
// CPU affinity pass their count, so it is not halved twice); all uses every
// available CPU.
function testWorkers(): number {
  const cpus = availableParallelism()
  const set = process.env.MOGU_CPUS?.trim()
  if (set === 'all') return cpus
  if (set && /^[1-9][0-9]*$/.test(set)) return Math.min(Number(set), cpus)
  return Math.max(1, Math.ceil(cpus / 2))
}

// The release commit contains the bundle itself, so it cannot encode its own Git SHA.
const build = process.env.MOGU_RELEASE_WEB === '1' ? pkg.version : webBuild()
export default defineConfig(({ mode }) => ({
  define: { __MOGU_WEB_BUILD__: JSON.stringify(build) },
  plugins: [
    vue(),
    {
      name: 'mogu-palettes',
      enforce: 'pre',
      transform(css, id) {
        if (id.endsWith('/src/styles/main.css')) return withPalettes(css)
      },
    },
    tailwindcss(),
    {
      name: 'mogu-embedded-gzip',
      apply: 'build',
      // Compress the final bytes after Vite rewrites chunk references. Keep
      // the original files for standalone hosting and the preview server.
      writeBundle({ dir }, bundle) {
        if (!dir) return
        // Identify the final, unmarked files in both builds. The same Git
        // revision can have different contents (e.g. a dirty checkout).
        const hash = createHash('sha256')
        for (const name of [...Object.keys(bundle), 'favicon.svg', 'THIRD_PARTY_NOTICES.txt'].sort()) {
          const path = join(dir, name)
          const bytes = readFileSync(path)
          hash.update(name + '\0' + bytes.length + '\0').update(bytes)
          if (/^assets\/[^/]+-[\w-]{8}\.(js|css)$/.test(name)) {
            writeFileSync(path + '.gz', gzipSync(bytes, { level: 9 }))
          }
        }
        const id = hash.digest('hex')
        if (mode === 'android') {
          const path = join(dir, 'index.html')
          writeFileSync(path, readFileSync(path, 'utf8').replace('<head>', `<head><meta name="mogu-android" content="${id}">`))
        } else {
          writeFileSync(join(dir, 'web-build.json'), JSON.stringify({ id, build, bridge: 1 }))
        }
      },
    },
  ],
  resolve: {
    alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) },
  },
  // The built app is a static site: it may be served from any path.
  base: './',
  build: {
    target: 'es2022',
    sourcemap: false,
    // A new client revision changes the entry chunk. Keep Vue cacheable
    // across app-only updates. Groups match in order: vendors first, then
    // app layers; their dependencies follow them. New groups only take
    // initial modules so on-demand chunks (highlight.js languages) stay lazy.
    rolldownOptions: {
      output: {
        codeSplitting: {
          groups: [
            { name: 'vue', test: /[\\/]node_modules[\\/](?:vue|@vue)[\\/]/ },
            { name: 'crypto', test: /[\\/]node_modules[\\/]@noble[\\/]/, tags: ['$initial'] },
            { name: 'markdown', test: /[\\/]node_modules[\\/](?:markdown-it|dompurify|highlight\.js)[\\/]/, tags: ['$initial'] },
            { name: 'core', test: /[\\/]src[\\/](?:stores|ui|lib|protocol|ext)[\\/]/, tags: ['$initial'] },
            { name: 'workspace', test: /[\\/]src[\\/]features[\\/](?:sidebar|composer)[\\/]/, tags: ['$initial'] },
          ],
        },
      },
    },
  },
  server: { host: '127.0.0.1', port: 5174 },
  preview: { host: '127.0.0.1' },
  test: {
    environment: 'happy-dom',
    // One happy-dom per worker; each file still gets its own VM context.
    pool: 'vmThreads',
    include: ['tests/**/*.test.ts', 'src/**/*.test.ts'],
    restoreMocks: true,
    maxWorkers: testWorkers(),
  },
}))
