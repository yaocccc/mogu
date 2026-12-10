// Shared helpers of the browser e2e tests (run by scripts/e2e.sh).
import { createServer } from 'node:http'
import { spawn } from 'node:child_process'
import { mkdirSync, openSync, readFileSync, chmodSync } from 'node:fs'
import { readFile, stat } from 'node:fs/promises'
import { extname, join, normalize } from 'node:path'
import { chromium } from 'playwright-core'

export const env = {
  url: process.env.MOGU_URL ?? '',
  token: process.env.MOGU_TOKEN ?? '',
  dist: process.env.WEB_DIST ?? '',
  shots: process.env.SHOT_DIR ?? '',
}

if (!env.url || !env.token || !env.dist) {
  throw new Error('run the e2e tests through scripts/e2e.sh')
}

const TYPES = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.json': 'application/json',
}

/** serve starts a static server of the built app on a free port. */
export async function serve(dir = env.dist) {
  const server = createServer(async (req, res) => {
    try {
      const path = normalize(decodeURIComponent(new URL(req.url ?? '/', 'http://x').pathname)).replace(/^([.][.][/\\])+/, '')
      let file = join(dir, path)
      if (!file.startsWith(dir)) throw new Error('outside')
      if ((await stat(file).catch(() => null))?.isDirectory()) file = join(file, 'index.html')
      const body = await readFile(file)
      res.writeHead(200, { 'content-type': TYPES[extname(file)] ?? 'application/octet-stream', 'cache-control': 'no-store' })
      res.end(body)
    } catch {
      res.writeHead(404)
      res.end('not found')
    }
  })
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve))
  const { port } = server.address()
  return { base: 'http://127.0.0.1:' + port, close: () => new Promise((r) => server.close(r)) }
}

/** launch starts headless Chromium from the local Playwright cache (never downloads). */
export async function launch() {
  return chromium.launch({ headless: true, executablePath: process.env.MOGU_CHROMIUM || undefined })
}

/** connectURL opens the app and connects through the #url=…&token=… fragment. */
export function connectURL(base) {
  return base + '/#url=' + encodeURIComponent(env.url) + '&token=' + encodeURIComponent(env.token)
}

/**
 * open creates a page connected to the sandbox daemon and waits for the
 * shell. The browser locale is fixed (en-US unless opts.locale says
 * otherwise), so the interface language never depends on the host.
 */
export async function open(browser, base, viewport = { width: 1440, height: 900 }, opts = {}) {
  const context = await browser.newContext({
    viewport,
    deviceScaleFactor: 1,
    colorScheme: opts.colorScheme ?? 'light',
    locale: opts.locale ?? 'en-US',
  })
  const page = await context.newPage()
  const errors = []
  page.on('pageerror', (e) => errors.push(String(e)))
  page.on('console', (m) => {
    if (m.type() === 'error') errors.push(m.text())
    // The token never reaches the console, whatever the level.
    if (env.token && m.text().includes(env.token)) errors.push('token in the console')
  })
  // Nothing is fetched except the app itself, the daemons' WebSockets and
  // their /healthz (asked only after a failed connection).
  const daemonHosts = new Set([env.url, ...(opts.daemons ?? [])].map((u) => new URL(u).host))
  page.on('request', (r) => {
    const u = new URL(r.url())
    const local = u.protocol === 'data:' || u.protocol === 'blob:' || r.url().startsWith(base + '/') || r.url() === base
    const daemon = daemonHosts.has(u.host) && (u.protocol === 'ws:' || u.protocol === 'wss:' || u.pathname.endsWith('/healthz'))
    if (!local && !daemon) errors.push('unexpected request: ' + u.protocol + '//' + u.host + u.pathname)
    if (env.token && r.url().includes(encodeURIComponent(env.token)) && u.protocol.startsWith('http')) errors.push('token in an HTTP request')
  })
  await page.goto(connectURL(base))
  await page.getByTestId('composer-input').waitFor({ timeout: 15000 })
  return { context, page, errors }
}

/** send types a message into the composer and presses Enter. */
export async function send(page, text) {
  const input = page.getByTestId('composer-input')
  await input.click()
  await input.fill(text)
  await input.press('Enter')
}

/**
 * closeSettings closes the settings dialog with its ×. Settings have no
 * Cancel or Done: every choice is already saved, so closing changes nothing.
 */
export async function closeSettings(page) {
  const dialog = page.getByRole('dialog')
  await dialog.locator('[data-close]').click()
  await dialog.waitFor({ state: 'hidden' })
}

export async function shot(page, name) {
  if (!env.shots) return ''
  const path = join(env.shots, name + '.png')
  await page.screenshot({ path, fullPage: false })
  return path
}

/**
 * startDaemon starts another sandbox mogud (its own state, agent, home and
 * project directories under the sandbox, the same fake Pi) on a free port,
 * and returns its address, token and a stop function. Stop it in finally.
 */
function withoutKeys(obj, keys) {
  const out = { ...obj }
  for (const k of keys) delete out[k]
  return out
}

export async function startDaemon(name) {
  const sandbox = process.env.MOGU_E2E
  const source = process.env.MOGU_SRC
  if (!sandbox || !source) throw new Error('run the e2e tests through scripts/e2e.sh')
  const root = join(sandbox, 'daemon-' + name)
  for (const d of ['state', 'agent', 'home', 'proj']) mkdirSync(join(root, d), { recursive: true })
  chmodSync(join(root, 'state'), 0o700)
  const child = spawn(join(sandbox, 'mogud'), ['--listen', '127.0.0.1:0', '--pi', join(source, 'tests/fake_rpc.py'), '--no-plan-usage'], {
    cwd: join(root, 'proj'),
    // Its own token: MOGU_TOKEN (the first daemon's, for the tests) is not passed on.
    env: { ...withoutKeys(process.env, ['MOGU_TOKEN', 'MOGU_URL']), HOME: join(root, 'home'), MOGU_STATE_DIR: join(root, 'state'), PI_CODING_AGENT_DIR: join(root, 'agent'), MOGU_TEST_DIR: root },
    stdio: ['ignore', openSync(join(root, 'daemon.out'), 'a'), openSync(join(root, 'daemon.err'), 'a')],
  })
  const kill = () => {
    try {
      child.kill('SIGTERM')
    } catch {
      /* gone */
    }
  }
  process.once('exit', kill)
  const deadline = Date.now() + 10000
  let found = null
  while (Date.now() < deadline) {
    try {
      found = JSON.parse(readFileSync(join(root, 'state', 'daemon.json'), 'utf8'))
      if (found.url && found.token) break
    } catch {
      /* not yet */
    }
    await new Promise((r) => setTimeout(r, 100))
  }
  if (!found?.url) {
    kill()
    throw new Error('the second mogud did not start: ' + readFileSync(join(root, 'daemon.err'), 'utf8'))
  }
  return {
    url: found.url,
    token: found.token,
    root,
    async stop() {
      if (child.exitCode !== null) return
      const exited = new Promise((r) => child.once('exit', r))
      kill()
      await Promise.race([exited, new Promise((r) => setTimeout(r, 10000))])
    },
  }
}
