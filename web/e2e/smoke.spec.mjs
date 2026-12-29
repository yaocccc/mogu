// Smoke test of the minimal loop: connect, send, stream, abort, reload.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { afterLayout, browserFixture, closeSettings, env, pairedInto, send, sendSettled, shot, sidebarAction, startDraft, waitBeforeDeadline } from './helpers.mjs'

const site = browserFixture()

test('connect, send, abort, and restore the viewed session on reload', async () => {
  // Playwright is looking at the actual network, not the RPC fixture adapter.
  const wires = []
  const { context, page, errors } = await site.open(undefined, {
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

  await page.getByTestId('empty-session').getByTestId('draft-project').waitFor()
  await sendSettled(page, 'hi')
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
  // Just one Noise exchange before the encrypted request and replies.
  assert.equal(pairs[0].sent.length, 2)
  assert.equal(pairs[0].received.length, 3)
  assert.equal(pairs[0].sent[0].length, 48)
  assert.equal(pairs[0].received[0].length, 48)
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
  await tab.goto(site.base)
  await pairedInto(tab, env.url)
  assert.equal(await tab.getByTestId('daemon-pair').count(), 0, 'a fresh tab asked to pair again')
  assert.ok(tabSockets.length >= 1 && tabSockets.every(p => p === '/ws'), 'fresh tab sockets: ' + tabSockets.join(','))
  await tab.close()
  assert.deepEqual(errors, [])
  console.log('screenshot', desktop)
  await context.close()
})

test('phone layout', async () => {
  const { context, page, errors } = await site.open({ width: 390, height: 844 }, { hasTouch: true })
  await page.getByTestId('empty-session').getByTestId('draft-project').waitFor()
  await afterLayout(page)
  const input = page.getByTestId('composer-input')
  assert.equal(await input.evaluate(el => el === document.activeElement), false, 'no keyboard on phone startup')
  const draft = await shot(page, 'smoke-mobile-draft')
  await page.getByRole('button', { name: /sidebar|侧栏/ }).click()
  await page.getByTestId('new-session').waitFor()
  await page.waitForTimeout(300)
  const drawer = await shot(page, 'smoke-mobile-drawer')
  assert.deepEqual(errors, [])
  console.log('screenshots', draft, drawer)
  await context.close()
})

test('New session focuses the composer, preserves the draft across chats and opens help', async t => {
  const { context, page, errors } = await site.open()
  t.after(() => context.close())
  const draft = page.getByTestId('empty-session').getByTestId('draft-project')
  const input = page.getByTestId('composer-input')
  await draft.waitFor({ timeout: 15000 })
  assert.ok(await input.isVisible() && await input.isEditable())
  assert.equal(await page.getByTestId('new-session').getAttribute('aria-current'), 'page')
  await input.fill('hi')
  assert.ok(await draft.isVisible(), 'typing keeps the draft picker')
  await input.press('Enter')
  const transcript = page.getByTestId('transcript')
  await transcript.getByText('Fixture prompt completed').waitFor({ timeout: 15000 })
  await page.getByTestId('stop').waitFor({ state: 'hidden', timeout: 15000 })
  assert.equal(await draft.count(), 0, 'the first message replaces the draft picker')
  const file = await page.locator('[data-testid="active-entry"][data-active="true"][title$=".jsonl"]').getAttribute('title')
  await startDraft(page)
  await waitBeforeDeadline(() => input.evaluate(el => el === document.activeElement), 5000, 'explicit New focuses the composer')
  await input.fill('unsent')
  await page.getByTestId('active-entry').and(page.getByTitle(file, { exact: true })).click()
  await transcript.getByText('Fixture prompt completed').waitFor()
  assert.equal(await draft.count(), 0)
  await startDraft(page)
  assert.equal(await input.inputValue(), 'unsent')
  assert.ok(await draft.isVisible())

  // Help lists the web keys and the registered commands; appearance has no
  // commands of its own, only /setting.
  await send(page, '/help')
  const help = page.getByTestId('help')
  await help.waitFor()
  const helpText = await help.innerText()
  for (const s of ['Shift+Enter', '/setting', '/help']) assert.ok(helpText.includes(s), 'help lacks ' + s)
  assert.doesNotMatch(helpText, /\/(theme|language|width|sidebar)\b/, 'help lists a removed command')
  await page.keyboard.press('Escape')
  await help.waitFor({ state: 'hidden' })
  assert.deepEqual(errors, [])
})

async function openSettings(page) {
  await sidebarAction(page, 'open-settings')
  const dialog = page.getByTestId('settings')
  await dialog.waitFor()
  return dialog
}

test('language and theme apply and save at once, closing keeps them, a reload too', async () => {
  const { context, page, errors } = await site.open()
  await page.getByTestId('empty-session').waitFor({ timeout: 15000 })
  let dialog = await openSettings(page)
  const label = page.getByTestId('new-session-label')
  await dialog.getByRole('radio', { name: '简体中文' }).click()
  await label.filter({ hasText: '新会话' }).waitFor() // previewed behind the dialog
  await dialog.getByRole('radio', { name: 'Mogu Dark', exact: true }).click()
  assert.equal(await page.evaluate(() => document.documentElement.dataset.theme), 'dark')
  // Nothing to confirm: no Cancel or Done, the × only closes.
  assert.equal(await dialog.getByTestId('settings-cancel').count(), 0)
  assert.equal(await dialog.getByTestId('settings-done').count(), 0)
  assert.equal(await dialog.getByRole('button', { name: /^(Cancel|Done|取消|完成)$/ }).count(), 0)
  await closeSettings(page)

  await page.reload()
  await page.getByTestId('empty-session').waitFor({ timeout: 15000 })
  assert.equal(await page.evaluate(() => document.documentElement.dataset.theme), 'dark')
  assert.equal(await label.innerText(), '新会话')
  const dark = await shot(page, 'smoke-desktop-draft-dark')

  // Esc closes too, and keeps what was just chosen.
  dialog = await openSettings(page)
  await dialog.getByRole('radio', { name: 'English' }).click()
  // Exact: other themes are named "GitHub Light", "Solarized Light" …
  await dialog.getByRole('radio', { name: 'Mogu Light', exact: true }).click()
  await label.filter({ hasText: 'New session' }).waitFor()
  await page.keyboard.press('Escape')
  await dialog.waitFor({ state: 'hidden' })
  assert.equal(await label.innerText(), 'New session')
  assert.equal(await page.evaluate(() => document.documentElement.dataset.theme), 'light')
  await page.reload()
  await label.filter({ hasText: 'New session' }).waitFor()
  assert.equal(await page.evaluate(() => document.documentElement.dataset.theme), 'light')
  assert.deepEqual(errors, [])
  console.log('screenshot', dark)
  await context.close()
})
