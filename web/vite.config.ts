import { availableParallelism } from 'node:os'
import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vitest/config'
import { withPalettes } from './src/styles/palettes.ts'
import vue from '@vitejs/plugin-vue'
import tailwindcss from '@tailwindcss/vite'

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

export default defineConfig({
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
  ],
  resolve: {
    alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) },
  },
  // The built app is a static site: it may be served from any path.
  base: './',
  build: {
    target: 'es2022',
    sourcemap: false,
    chunkSizeWarningLimit: 900,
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
})
