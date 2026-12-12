import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vitest/config'
import { withPalettes } from './src/styles/palettes.ts'
import vue from '@vitejs/plugin-vue'
import tailwindcss from '@tailwindcss/vite'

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
    include: ['tests/**/*.test.ts', 'src/**/*.test.ts'],
    restoreMocks: true,
  },
})
