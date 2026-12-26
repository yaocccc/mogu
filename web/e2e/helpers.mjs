// Shared helpers of the browser e2e tests (run by scripts/e2e.sh).
import { createServer, request } from 'node:http'
import { after, before } from 'node:test'
import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { mkdirSync, openSync, readFileSync, chmodSync, writeFileSync } from 'node:fs'
import { mkdir, readFile, stat, writeFile } from 'node:fs/promises'
import { extname, join, normalize } from 'node:path'
import { chromium } from 'playwright-core'
import { secureSocket } from '../src/protocol/secure.mjs'
import { rpcDist, observeRPC, routeRPC } from './rpc.mjs'

// Send a real press and release so tests catch accidental taps after a hold.
export async function holdRow(page, row, move = 0) {
  await row.scrollIntoViewIfNeeded()
  const rect = await row.boundingBox()
  const x = rect.x + rect.width / 2, y = rect.y + rect.height / 2
  const session = await page.context().newCDPSession(page)
  try {
    const touch = (type, touchPoints) => session.send('Input.dispatchTouchEvent', { type, touchPoints })
    await touch('touchStart', [{ x, y }])
    if (move) await touch('touchMove', [{ x, y: y + move }])
    await page.waitForTimeout(580)
    await touch('touchEnd', [])
  } finally {
    await session.detach()
  }
}

function readPrimaryDaemon() {
  const stateDir = process.env.MOGU_STATE_DIR
  if (!stateDir) return null
  try {
    return JSON.parse(readFileSync(join(stateDir, 'daemon.json'), 'utf8'))
  } catch {
    return null
  }
}

const primaryDaemon = (!process.env.MOGU_URL || !process.env.MOGU_TOKEN || !process.env.MOGU_SOCKET)
  ? readPrimaryDaemon() : null

export const env = {
  url: process.env.MOGU_URL || primaryDaemon?.url || '',
  token: process.env.MOGU_TOKEN || primaryDaemon?.token || '', // the master token: must never reach the browser
  socket: process.env.MOGU_SOCKET || primaryDaemon?.socket || '',
  dist: process.env.WEB_DIST ?? '',
  shots: process.env.SHOT_DIR ?? '',
}

if (!env.dist || (!process.env.MOGU_NO_PRIMARY_DAEMON && (!env.url || !env.token || !env.socket))) {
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
      const root = req.headers['x-mogu-rpc-fixture'] ? await rpcDist(dir) : dir
      let file = join(root, path)
      if (!file.startsWith(root)) throw new Error('outside')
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

/** launch connects to the shared Chromium server when provided, else launches locally. */
export async function launch() {
  if (process.env.MOGU_BROWSER_WS) return chromium.connect(process.env.MOGU_BROWSER_WS)
  return chromium.launch({ headless: true, executablePath: process.env.MOGU_CHROMIUM || undefined })
}

// Each suite starts its own HTTP server and connects to the shared Chromium
// server (or launches one); every open creates a fresh isolated BrowserContext.
// Pair one real Noise device credential per sandbox daemon so tests that are not
// exercising the pairing UI skip repeating the interactive PIN/approval round-trip.
export function browserFixture(prepare) {
  let browser, server, paired
  before(async () => {
    const [, , pair] = await Promise.all([
      serve().then(s => (server = s)),
      launch().then(b => (browser = b)),
      (async () => {
        if (prepare) await prepare()
        if (!env.url || !env.socket) return null
        return pairDevice('e2e')
      })(),
    ])
    if (pair) paired = { url: env.url, credential: pair.credential, deviceId: pair.deviceId }
  })
  after(async () => {
    try {
      await browser?.close()
    } finally {
      await server?.close()
    }
  })
  return {
    get browser() { return browser },
    get base() { return server.base },
    get paired() { return paired },
    open: (viewport, opts) => open(browser, server.base, viewport, opts?.onWire || opts?.pair ? opts : { ...opts, paired: opts?.paired ?? paired }),
  }
}

export async function waitBeforeDeadline(fn, ms, what) {
  const end = Date.now() + ms
  while (Date.now() < end) {
    if (await fn()) return
    await new Promise((r) => setTimeout(r, 25))
  }
  throw new Error('timed out waiting for ' + what)
}

// These DOM polls get one last observation before checking for expiry.
export async function poll(fn, ms, timeoutMessage) {
  const end = Date.now() + ms
  for (;;) {
    const value = await fn()
    if (value) return value
    if (Date.now() > end) throw new Error(timeoutMessage)
    await new Promise((r) => setTimeout(r, 20))
  }
}

/** waitForDrawer waits deterministically for the phone sidebar drawer slide transition to finish. */
export async function waitForDrawer(page, isOpen = true) {
  if (isOpen) {
    await page.getByTestId('new-session').waitFor()
    await page.waitForFunction(() => {
      const aside = document.querySelector('aside[aria-hidden="false"]')
      if (!aside) return false
      const box = aside.getBoundingClientRect()
      const anims = typeof aside.getAnimations === 'function' ? aside.getAnimations() : []
      return box.width > 0 && Math.abs(box.left) < 0.01 && box.right <= innerWidth + 0.5 &&
        anims.every(a => a.playState !== 'running')
    }, null, { timeout: 5000 })
  } else {
    await page.waitForFunction(() => {
      const aside = document.querySelector('aside[aria-hidden]')
      if (!aside) return true
      if (aside.getAttribute('aria-hidden') !== 'true') return false
      const box = aside.getBoundingClientRect()
      const anims = typeof aside.getAnimations === 'function' ? aside.getAnimations() : []
      return (getComputedStyle(aside).visibility === 'hidden' || box.right <= 1) &&
        anims.every(a => a.playState !== 'running')
    }, null, { timeout: 5000 })
  }
}

export class Wire {
  constructor() {
    this.next = 1
    this.pending = new Map()
  }
  async connect(onFrame, daemon = { url: env.url, socket: env.socket }) {
    const url = new URL(daemon.url)
    const credential = await pairCredential('wire', daemon)
    this.ws = secureSocket(url.href, credential)
    await new Promise((resolve, reject) => {
      this.ws.onopen = resolve
      this.ws.onerror = reject
    })
    this.ws.onmessage = (e) => {
      const f = JSON.parse(e.data)
      onFrame?.(f)
      if (f.id && this.pending.has(f.id)) {
        const p = this.pending.get(f.id)
        this.pending.delete(f.id)
        if (f.error) p.reject(new Error(f.error.code + ': ' + f.error.message))
        else p.resolve(f.result)
      }
    }
  }
  call(method, params) {
    const id = this.next++
    this.ws.send(JSON.stringify({ id, method, params }))
    return new Promise((resolve, reject) => this.pending.set(id, { resolve, reject }))
  }
  close() {
    this.ws?.close()
  }
}

// A second client of the sandbox daemon, for driving the session directly.
export class RoutedWire extends Wire {
  async connect() {
    await super.connect((f) => {
      if (f.event === 'session.operationChanged' && f.data.state === 'completed')
        this.onCompleted?.(f.data.operationId)
    })
  }
  async bind(session) {
    const { meta } = await this.call('session.subscribe', { session, maxBytes: 64 * 1024, toolDisplay: true })
    assert.ok(meta.logicalId && meta.activeRoute, 'browser writer has no active logical route')
    this.target = { session, routeId: meta.activeRoute, thinking: meta.activeThinking }
  }
  async submit(text, images) {
    const operationId = crypto.randomUUID()
    const op = await this.call('session.submit', { ...this.target, operationId, intent: 'next', text, images })
    assert.equal(op.operationId, operationId)
    // Don't fill the bounded next queue: a native ACK is not a terminal event.
    const deadline = Date.now() + 10000
    for (;;) {
      const saved = await this.call('operations.get', { operationId })
      assert.ok(['registered','queued','send_attempting','accepted','completed'].includes(saved.state), saved.state)
      if (saved.state === 'completed') return
      assert.ok(Date.now() < deadline, 'timed out: settlement of ' + operationId)
      // Wake the serial sender as soon as the event arrives. Always check the
      // receipt and keep polling if the event raced the previous query.
      await new Promise(resolve => {
        const timer = setTimeout(resolve, 25)
        this.onCompleted = id => {
          if (id !== operationId) return
          clearTimeout(timer)
          resolve()
        }
      })
      this.onCompleted = undefined
    }
  }
}

/**
 * control calls the daemon's host-only pairing control on its private Unix
 * socket (what `mogud --pair` does on the daemon host).
 */
export function control(path, body, socket = env.socket) {
  return new Promise((resolve, reject) => {
    const data = body === undefined ? '' : JSON.stringify(body)
    const req = request({ socketPath: socket, path, method: body === undefined && path.endsWith('/status') ? 'GET' : 'POST', headers: { 'content-type': 'application/json', 'content-length': Buffer.byteLength(data) } }, (res) => {
      let text = ''
      res.on('data', (c) => (text += c))
      res.on('end', () => (res.statusCode >= 300 ? reject(new Error(path + ': HTTP ' + res.statusCode)) : resolve(text ? JSON.parse(text) : {})))
    })
    req.on('error', reject)
    req.end(data)
  })
}

/** pairingLink is the Web UI link `mogud --pair` hands out, for a fresh pairing window. */
export async function pairingLink(base, daemon = { url: env.url, socket: env.socket }) {
  const opened = await control('/pairing/open', {}, daemon.socket)
  return { href: base + '/#daemon=' + encodeURIComponent(daemon.url) + '&pin=' + opened.invite, windowId: opened.windowId }
}

/**
 * pairedInto waits until an approved pairing has entered the daemon at url:
 * the pairing form is gone and the header's connection is open to exactly
 * that host:port (not the workspace the page had before).
 */
export async function pairedInto(page, url) {
  const where = new URL(url).host
  await page.waitForFunction((where) => {
    if (document.querySelector('[data-testid="daemon-pair"]')) return false
    const header = document.querySelector('[data-testid="main-header"]')
    const description = header?.getAttribute('aria-description')
    return header?.getAttribute('data-state') === 'open' && description?.includes('(' + where + ')')
  }, where, { timeout: 15000 })
  await page.getByTestId('home').or(page.getByTestId('composer-input')).waitFor({ timeout: 15000 })
}

/** Exercise sidebar navigation on both layouts. */
export async function sidebarAction(page, id) {
  const action = page.getByTestId(id)
  if (await page.locator('aside[aria-hidden="true"]').count() || !await action.isVisible()) {
    await page.getByTestId('show-sidebar').click()
  }
  await action.click()
}

export async function startDraft(page) {
  await sidebarAction(page, 'new-session')
  await page.getByTestId('composer-input').waitFor()
}

export async function showHome(page) {
  await sidebarAction(page, 'open-home')
  await page.getByTestId('home').waitFor()
  assert.equal(await page.getByTestId('composer-input').count(), 0)
}

/**
 * pairPage pairs a page through the real UI: the pairing link fills in the
 * form, the page shows the check code and the host approves exactly that
 * code. The page then enters the daemon by itself. Pairings are always kept
 * in the context (localStorage), so other pages connect without pairing.
 */
export async function pairPage(page, base, daemon = { url: env.url, socket: env.socket }, home = false) {
  const link = await pairingLink(base, daemon)
  await page.goto(link.href)
  await page.getByTestId('daemon-pair').waitFor({ timeout: 15000 })
  await page.getByTestId('connect-submit').click()
  const check = (await page.getByTestId('pair-check').innerText({ timeout: 15000 })).trim()
  await control('/pairing/approve', link.windowId ? { check, windowId: link.windowId } : { check }, daemon.socket)
  await pairedInto(page, daemon.url)
  if (!home && await page.getByTestId('home').isVisible()) await startDraft(page)
}

/**
 * pairForm completes the pairing form already on the page (its address
 * filled in): a fresh PIN from the daemon host, then the host approves the
 * check code the page shows, and the page enters that daemon by itself.
 */
export async function pairForm(page, daemon = { url: env.url, socket: env.socket }) {
  const opened = await control('/pairing/open', {}, daemon.socket)
  await page.getByTestId('pair-pin').fill(opened.invite)
  await page.getByTestId('connect-submit').click()
  const check = (await page.getByTestId('pair-check').innerText({ timeout: 15000 })).trim()
  await control('/pairing/approve', opened.windowId ? { check, windowId: opened.windowId } : { check }, daemon.socket)
  await pairedInto(page, daemon.url)
}

/**
 * pairCredential pairs a Node-side client (no browser) and returns its
 * device credential, for test clients that drive a session directly.
 */
export async function pairCredential(label, daemon) {
  return (await pairDevice(label, daemon)).credential
}

export async function pairDevice(label = 'e2e', daemon = { url: env.url, socket: env.socket }) {
  const opened = await control('/pairing/open', {}, daemon.socket)
  const pairURL = new URL(daemon.url)
  pairURL.pathname = pairURL.pathname.replace(/[^/]*$/, 'pair')
  const ws = secureSocket(pairURL.href, opened.invite, true)
  try {
    return await new Promise((resolve, reject) => {
      ws.onclose = () => reject(new Error('pairing socket closed'))
      ws.onopen = () => ws.send(JSON.stringify({ version: 2, invite: opened.invite, label }))
      ws.onmessage = (e) => {
        const m = JSON.parse(e.data)
        if (m.version !== 2) return reject(new Error('unexpected pairing version'))
        if (m.state === 'pending') control('/pairing/approve', { check: m.check, windowId: opened.windowId }, daemon.socket).catch(reject)
        else if (m.state === 'approved') resolve(m)
        else reject(new Error('pairing failed'))
      }
    })
  } finally { ws.close() }
}

/**
 * open creates a page connected to the sandbox daemon and waits for the
 * shell. The browser locale is fixed (en-US unless opts.locale says
 * otherwise), so the interface language never depends on the host.
 */
export async function open(browser, base, viewport = { width: 1440, height: 900 }, opts = {}) {
  const storage = []
  if (opts.prefs) {
    for (const [key, value] of Object.entries(opts.prefs)) {
      storage.push({ name: 'mogu.web.v1:pref:' + key, value: JSON.stringify(value) })
    }
  }
  if (opts.paired) {
    const profile = { id: 'e2e', url: opts.paired.url, deviceId: opts.paired.deviceId, remember: true }
    storage.push(
      { name: 'mogu.web.v1:daemons', value: JSON.stringify({ v: 1, current: profile.id, profiles: [profile] }) },
      { name: 'mogu.web.v1:daemon-credential:' + profile.id, value: JSON.stringify({ url: opts.paired.url, credential: opts.paired.credential }) },
    )
  }
  const context = await browser.newContext({
    viewport,
    deviceScaleFactor: 1,
    hasTouch: opts.hasTouch,
    isMobile: opts.isMobile,
    colorScheme: opts.colorScheme ?? 'light',
    locale: opts.locale ?? 'en-US',
    // Seed the first load only: reloading must exercise actual persistence.
    storageState: storage.length ? { cookies: [], origins: [{ origin: base, localStorage: storage }] } : undefined,
  })
  const page = await context.newPage()
  const errors = opts.errors ?? []
  if (opts.clock) await page.clock.install()
  if (opts.initScript) {
    if (Array.isArray(opts.initScript)) await page.addInitScript(...opts.initScript)
    else await page.addInitScript(opts.initScript)
  }
  if (opts.routeRPC) await routeRPC(context, base, opts.routeRPC)
  if (opts.onSocket) await observeRPC(page, base, opts.onSocket, opts.socketFilter)
  if (opts.onWire) page.on('websocket', opts.onWire)
  page.on('pageerror', (e) => errors.push(String(e)))
  page.on('console', (m) => {
    if (m.type() === 'error') errors.push(m.text())
    // The master token never reaches the console, whatever the level.
    if (env.token && m.text().includes(env.token)) errors.push('token in the console')
    if (m.text().includes('mogu_dev_')) errors.push('credential in the console')
  })
  // Nothing is fetched except the app itself, the daemons' WebSockets and
  // their /healthz (asked only after a failed connection).
  const daemonHosts = new Set([env.url, ...(opts.daemons ?? [])].filter(Boolean).map((u) => new URL(u).host))
  page.on('request', (r) => {
    const u = new URL(r.url())
    const local = u.protocol === 'data:' || u.protocol === 'blob:' || r.url().startsWith(base + '/') || r.url() === base
    const daemon = daemonHosts.has(u.host) && (u.protocol === 'ws:' || u.protocol === 'wss:' || u.pathname.endsWith('/healthz'))
    if (!local && !daemon) errors.push('unexpected request: ' + u.protocol + '//' + u.host + u.pathname)
    if (env.token && r.url().includes(encodeURIComponent(env.token)) && u.protocol.startsWith('http')) errors.push('token in an HTTP request')
  })
  if (opts.paired) {
    await page.goto(base)
    await pairedInto(page, opts.paired.url)
    if (!opts.home && await page.getByTestId('home').isVisible()) await startDraft(page)
  } else {
    await pairPage(page, base, undefined, opts.home)
  }
  return { context, page, errors }
}

/** Measure text from the visible image glyph and controls from their hit targets. */
export async function assertExpandedInsets(page, textInset, controlInset) {
  const layout = await page.getByTestId('composer-box').evaluate(box => {
    const outer = box.getBoundingClientRect()
    const input = box.querySelector('textarea')
    const area = input.getBoundingClientRect()
    const style = getComputedStyle(input)
    const image = box.querySelector('[data-testid="attach"] path')
    const send = box.querySelector('[data-testid="send"]').getBoundingClientRect()
    const caret = area.left + parseFloat(style.paddingLeft)
    return {
      offset: caret - image.getBoundingClientRect().left,
      text: [caret - outer.left, outer.right - area.right + parseFloat(style.paddingRight)],
      send: [outer.right - send.right, outer.bottom - send.bottom],
    }
  })
  assert.ok(Math.abs(layout.offset) <= 1, 'multiline text aligns with the image icon')
  assert.deepEqual(layout.text, [textInset, textInset], 'matching left and right text insets')
  assert.deepEqual(layout.send, [controlInset, controlInset], 'matching right and bottom Send insets')
}

/** send types a message into the composer and presses Enter. */
export async function send(page, text) {
  const input = page.getByTestId('composer-input')
  await input.click()
  await input.fill(text)
  await input.press('Enter')
}

/** sendSettled sends a message and waits for the new fixture reply. */
export async function sendSettled(page, text) {
  const before = await page.getByText('Fixture prompt completed').count()
  await send(page, text)
  await page.getByText('Fixture prompt completed').nth(before).waitFor({ timeout: 15000 })
}

/** newLiveSession sends a first turn in a new session and returns its handle, as seen by the wire client. */
export async function newLiveSession(page, wire) {
  const known = new Set((await wire.call('sessions.live', {})).sessions.map((s) => s.session))
  await page.getByTestId('empty-session').waitFor()
  await sendSettled(page, 'hi')
  let handle = ''
  for (let i = 0; i < 200 && !handle; i++) {
    handle = (await wire.call('sessions.live', {})).sessions.map((s) => s.session).find((s) => !known.has(s)) ?? ''
    if (!handle) await page.waitForTimeout(25)
  }
  assert.ok(handle, 'no new session')
  return handle
}

/** installPlugins copies examples/plugins/<id>.lua into the sandbox's own state directory and enables each. */
export async function installPlugins(ids) {
  const root = process.env.MOGU_E2E
  assert.match(root, /^\/tmp\/mogu-e2e\.\w+$/)
  assert.equal(process.env.HOME, join(root, 'home'))
  assert.equal(process.env.MOGU_STATE_DIR, join(root, 'state'))
  const dir = join(root, 'state', 'plugins')
  await mkdir(dir, { recursive: true, mode: 0o700 })
  for (const id of ids) {
    const code = await readFile(new URL(`../../examples/plugins/${id}.lua`, import.meta.url))
    try {
      await writeFile(join(dir, id + '.lua'), code, { flag: 'wx', mode: 0o600 })
    } catch (err) {
      if (err?.code !== 'EEXIST') throw err
    }
  }
  const wire = new Wire()
  await wire.connect()
  try {
    for (const id of ids) await wire.call('plugins.setEnabled', { id, enabled: true })
  } finally {
    wire.close()
  }
}

/** pageErrors collects the page's uncaught errors. */
export function pageErrors(page) {
  const errors = []
  page.on('pageerror', (e) => errors.push(String(e)))
  return errors
}

/** setupProject answers the project setup a sandbox daemon without a project for its directory asks for first. */
export async function setupProject(page, name) {
  await page.waitForFunction(() => document.querySelector('[data-testid="project-setup"],[data-testid="project-button"]'))
  if (await page.getByTestId('project-setup').isVisible()) {
    await page.getByTestId('project-setup').click()
    await page.getByTestId('project-form').waitFor()
    if (name) await page.getByTestId('project-name').fill(name)
    await page.getByTestId('project-save').click()
    await page.getByTestId('project-form').waitFor({ state: 'detached' })
  }
  await page.getByTestId('project-button').waitFor()
}

/** contentColumns measures the transcript and composer columns (and the run state) on screen. */
export async function contentColumns(page) {
  return page.evaluate(() => {
    const box = (sel) => {
      const el = document.querySelector(sel)
      if (!el) return null
      const r = el.getBoundingClientRect()
      const s = getComputedStyle(el)
      return { left: r.left, right: r.right, text: r.width - parseFloat(s.paddingLeft) - parseFloat(s.paddingRight) }
    }
    return { messages: box('[data-testid="transcript-column"]'), composer: box('[data-testid="composer-column"]'), working: box('[data-testid="working"]') }
  })
}

/** assertColumnsAligned checks that the messages and the composer share both edges. */
export function assertColumnsAligned(c, what) {
  assert.ok(c.messages && c.composer, what + ': missing column ' + JSON.stringify(c))
  assert.ok(Math.abs(c.messages.left - c.composer.left) <= 1 && Math.abs(c.messages.right - c.composer.right) <= 1, what + ': edges differ ' + JSON.stringify(c))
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

/**
 * pickAppearance opens Settings at Appearance, makes one choice and closes
 * the dialog; every choice is saved at once.
 */
export async function pickAppearance(page, choose) {
  if (await page.getByTestId('home').isVisible()) await sidebarAction(page, 'open-settings')
  else await send(page, '/setting')
  const dialog = page.getByRole('dialog')
  await dialog.getByTestId('theme-grid').waitFor({ timeout: 5000 })
  await choose(dialog)
  await closeSettings(page)
  if (await page.locator('aside[aria-hidden="false"]').count()) await page.keyboard.press('Escape')
}

export async function waitForPalette(page, id) {
  // Wait for the rendered colours, not unrelated motion like a spinner.
  await page.waitForFunction((id) => {
    if (document.documentElement.dataset.palette !== id) return false
    // Chromium can retain finished transitions on offscreen lazy rows.
    return !document.getAnimations().some(a => a instanceof CSSTransition &&
      a.playState !== 'finished' && /color$|^fill$|^stroke$/.test(a.transitionProperty))
  }, id, { timeout: 5000 })
}

/** pickTheme chooses a theme by ID ("light", "nord" …) in Settings. */
export const pickTheme = (page, id) => pickAppearance(page, (d) => d.locator(`[data-theme-option="${id}"]`).click())

/** pickThinking shows (true) or hides (false) the model's thinking in Settings. */
export const pickThinking = (page, show) =>
  pickAppearance(page, (d) => d.getByTestId('setting-thinking').getByRole('radio', { name: show ? 'Show' : 'Hide', exact: true }).click())

/** pickWidth chooses the content width (760, 900 or 1200) in Settings. */
export const pickWidth = (page, px) =>
  pickAppearance(page, (d) => d.getByTestId('setting-width').getByRole('radio', { name: String(px), exact: true }).click())

// Let font layout and the transcript's ResizeObserver corrections reach paint.
export async function afterLayout(page) {
  await page.evaluate(async () => {
    await document.fonts.ready
    await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
  })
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
  // A routed draft must select an advertised native model before starting.
  writeFileSync(join(root,'agent','models.json'), JSON.stringify({providers:{test:{models:[{id:'fixture-model'}, {id:'fixture-second'}]}}}), {mode:0o600})
  const child = spawn(join(sandbox, 'mogud'), ['--listen', '127.0.0.1:0', '--backend-bin', `pi=${join(source, 'tests/fake_rpc.py')}`, '--no-plan-usage'], {
    cwd: join(root, 'proj'),
    // Its own token/socket/PID: primary daemon env vars are not passed on.
    env: { ...withoutKeys(process.env, ['MOGU_TOKEN', 'MOGU_URL', 'MOGU_SOCKET', 'MOGU_DAEMON_PID']), HOME: join(root, 'home'), MOGU_STATE_DIR: join(root, 'state'), PI_CODING_AGENT_DIR: join(root, 'agent'), MOGU_TEST_DIR: root },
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
      if (found.url && found.socket) break
    } catch {
      /* not yet */
    }
    await new Promise((r) => setTimeout(r, 20))
  }
  if (!found?.url) {
    kill()
    throw new Error('the second mogud did not start: ' + readFileSync(join(root, 'daemon.err'), 'utf8'))
  }
  return {
    url: found.url,
    token: found.token,
    socket: found.socket,
    root,
    async stop() {
      if (child.exitCode !== null || child.signalCode !== null) return
      await new Promise(resolve => {
        // Escalate to SIGKILL on timeout so a stuck secondary daemon cannot linger.
        const timer = setTimeout(() => {
          try { child.kill('SIGKILL') } catch { /* gone */ }
          resolve()
        }, 10000)
        child.once('exit', () => {
          clearTimeout(timer)
          resolve()
        })
        kill()
      })
    },
  }
}
