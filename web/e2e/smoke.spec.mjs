// Smoke test of the minimal loop: connect, send, stream, abort, reload.
import { after, before, test } from 'node:test'
import assert from 'node:assert/strict'
import { env, launch, open, pairedInto, send, serve, shot } from './helpers.mjs'

let server
let browser

before(async () => {
  server = await serve()
  browser = await launch()
})

after(async () => {
  await browser?.close()
  await server?.close()
})

test('connect, send, abort, and restore the viewed session on reload', async () => {
  // Playwright is looking at the actual network, not the RPC fixture adapter.
  const wires = []
  const { context, page, errors } = await open(browser, server.base, undefined, {
    onWire(socket) {
      const wire = { path: new URL(socket.url()).pathname, sent: [], received: [] }
      wires.push(wire)
      socket.on('framesent', ({ payload }) => wire.sent.push(payload))
      socket.on('framereceived', ({ payload }) => wire.received.push(payload))
    },
  })
  // The pairing must not leak into browser navigation. It is always kept in
  // this browser (a device credential), never the daemon's master token.
  assert.ok(!page.url().includes('token'), 'token left in the address: ' + page.url())
  const storage = await page.evaluate(() => ({ local: JSON.stringify(localStorage), session: JSON.stringify(sessionStorage) }))
  assert.ok(!storage.local.includes(env.token) && !storage.session.includes(env.token), 'master token in web storage')
  assert.match(storage.local, /mogu_dev_/, 'device credential not kept in this browser')

  await page.getByTestId('home').waitFor()
  await send(page, 'hi')
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  assert.ok(await page.locator('[data-role="user"]', { hasText: 'hi' }).first().isVisible())

  await send(page, '/mogu-slow')
  await page.getByTestId('stop').waitFor({ timeout: 10000 })
  await page.getByText('slow3').first().waitFor({ timeout: 10000 })
  // The run state is above the composer, outside the scrolling transcript.
  const working = page.getByTestId('working')
  assert.equal(await working.getAttribute('data-state'), 'spin')
  assert.ok(await working.evaluate((el) => !el.closest('[data-testid="transcript"]')), 'the run state scrolls with the messages')
  await shot(page, 'smoke-desktop-working')
  await page.getByTestId('stop').click()
  await page.getByTestId('stop').waitFor({ state: 'hidden', timeout: 10000 })
  await page.waitForTimeout(500)
  assert.equal(await page.getByText('SLOW_DONE').count(), 0, 'the run was not aborted')
  const desktop = await shot(page, 'smoke-desktop')

  // The selected Pi session reopens without a click in RECENTS.
  await page.reload()
  await page.locator('[data-testid="active-entry"][data-active="true"]').waitFor({ timeout: 15000 })
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  assert.ok(await page.getByText('/mogu-slow').first().isVisible(), 'the session did not load')
  assert.ok(!page.url().includes('token'))
  const pairs = wires.filter(w => w.path === '/pair')
  const devices = wires.filter(w => w.path === '/ws')
  assert.equal(pairs.length, 1, 'reload should not pair again')
  assert.ok(devices.length >= 2, 'expected fresh encrypted connection after reload')
  for (const wire of wires) {
    for (const frame of [...wire.sent, ...wire.received]) {
      assert.ok(Buffer.isBuffer(frame), 'plaintext WebSocket frame')
      for (const clear of ['"invite"', 'mogu_dev_', 'daemon.info', '/mogu-slow', 'Fixture prompt completed']) {
        assert.ok(!frame.includes(clear), 'cleartext in a WebSocket frame')
      }
    }
  }
  const lengths = frames => frames.slice(0, 2).map(f => f.length)
  assert.deepEqual(lengths(pairs[0].sent), [48, 48]) // CPace A, Noise 1
  assert.deepEqual(lengths(pairs[0].received), [32, 48]) // CPace B, Noise 2
  for (const device of devices) {
    assert.equal(device.sent[0].length, 112) // nonce, lookup tag, Noise 1
    assert.deepEqual(lengths(device.received), [48, 19]) // Noise 2, sealed ok
  }
  assert.ok(!devices[0].sent[0].equals(devices.at(-1).sent[0]), 'reused hello')

  // The pairing was kept without asking: a brand-new tab of this browser
  // connects with the saved device credential, no PIN or pairing socket.
  const tab = await context.newPage()
  tab.on('pageerror', (e) => errors.push(String(e)))
  const tabSockets = []
  tab.on('websocket', (socket) => tabSockets.push(new URL(socket.url()).pathname))
  await tab.goto(server.base)
  await pairedInto(tab, env.url)
  assert.equal(await tab.getByTestId('daemon-pair').count(), 0, 'a fresh tab asked to pair again')
  assert.ok(tabSockets.length >= 1 && tabSockets.every(p => p === '/ws'), 'fresh tab sockets: ' + tabSockets.join(','))
  await tab.close()
  assert.deepEqual(errors, [])
  console.log('screenshot', desktop)
  await context.close()
})

test('phone layout', async () => {
  const { context, page, errors } = await open(browser, server.base, { width: 390, height: 844 })
  await page.getByTestId('home').waitFor()
  const home = await shot(page, 'smoke-mobile-home')
  await page.getByRole('button', { name: /sidebar|侧栏/ }).click()
  await page.getByTestId('new-session').waitFor()
  await page.waitForTimeout(300)
  const drawer = await shot(page, 'smoke-mobile-drawer')
  assert.deepEqual(errors, [])
  console.log('screenshots', home, drawer)
  await context.close()
})
