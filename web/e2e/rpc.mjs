// Playwright's network hooks see ciphertext. Install JSON fixtures only in
// the separate sandbox build, leaving the ordinary dist and wire untouched.
import { EventEmitter, on } from 'node:events'
import { stat } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'
import { join } from 'node:path'

const building = new Map()

export async function rpcDist(dist) {
  const outDir = join(dist, '../rpc-dist')
  if (await stat(join(outDir, 'index.html')).catch(() => null)) return outDir
  let pending = building.get(outDir)
  if (!pending) {
    pending = (async () => {
      const prevSkipGit = process.env.MOGU_SKIP_GIT_BUILD
      process.env.MOGU_SKIP_GIT_BUILD = '1'
      try {
        const { build } = await import('vite')
        await build({
          root: fileURLToPath(new URL('../', import.meta.url)),
          ...(process.env.MOGU_VITE_CACHE_DIR ? { cacheDir: process.env.MOGU_VITE_CACHE_DIR } : {}),
          logLevel: 'warn',
          resolve: { alias: [{
            find: /^\.\/secure\.mjs$/,
            replacement: fileURLToPath(new URL('./rpc-socket.mjs', import.meta.url)),
          }] },
          build: {
            outDir,
            emptyOutDir: false,
            minify: false,
            cssMinify: false,
            reportCompressedSize: false,
          },
        })
      } finally {
        if (prevSkipGit === undefined) delete process.env.MOGU_SKIP_GIT_BUILD
        else process.env.MOGU_SKIP_GIT_BUILD = prevSkipGit
      }
      return outDir
    })()
    building.set(outDir, pending)
    pending.finally(() => building.delete(outDir))
  }
  return pending
}

// Only opt-in Playwright pages receive this build. No production bundle,
// daemon request, or real WebSocket is modified by this HTTP asset route.
function install(target, base) {
  return target.route(base + '/**', route => route.continue({
    headers: { ...route.request().headers(), 'x-mogu-rpc-fixture': '1' },
  }))
}

export async function observeRPC(page, base, subscribe, filter) {
  await install(page, base)
  if (filter) {
    await page.addInitScript(f => { globalThis.__observeRPCFilter = f }, filter)
    if (page.url() !== 'about:blank') {
      await page.evaluate(f => { globalThis.__observeRPCFilter = f }, filter).catch(() => {})
    }
  }
  const sockets = new Map()
  return page.exposeFunction('__observeRPC', (id, event, payload) => {
    if (!sockets.has(id)) {
      const socket = new EventEmitter()
      sockets.set(id, socket)
      subscribe(socket)
    }
    sockets.get(id).emit(event, { payload })
  })
}

export async function waitForReply(socket, predicate) {
  for await (const [frame] of on(socket, 'framereceived', { signal: AbortSignal.timeout(15000) })) {
    if (predicate(frame)) return frame
  }
}

// A request may be answered locally (including a deferred answer). A
// response may be replaced. Undefined means forward the original unchanged.
export async function routeRPC(context, base, makeHandlers) {
  await install(context, base)
  const sockets = new Map()
  return context.exposeFunction('__routeRPC', async (id, direction, text) => {
    if (!sockets.has(id)) sockets.set(id, makeHandlers())
    const handle = sockets.get(id)[direction]
    if (handle) return JSON.stringify(await handle(JSON.parse(text)))
  })
}
