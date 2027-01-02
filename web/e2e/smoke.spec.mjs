// Smoke test of the minimal loop: connect, send, stream, abort, reload.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { afterLayout, browserFixture, closeSettings, env, pairedInto, send, sendSettled, shot, sidebarAction, startDraft, waitBeforeDeadline, waitForOpenDrawer } from './helpers.mjs'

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
  await waitForOpenDrawer(page)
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

test('settings: Tab/Shift+Tab navigation, split alignment, parent back and draft protection', async t => {
  const { context, page, errors } = await site.open({ width: 1280, height: 800 })
  t.after(() => context.close())
  await page.getByTestId('empty-session').waitFor({ timeout: 15000 })
  const dialog = await openSettings(page)

  // Initial focus is on the active tab. Arrow keys and Home/End do not switch tabs.
  const activeSection = () => dialog.locator('[role="tabpanel"]').getAttribute('data-section')
  const activeId = () => page.evaluate(() => document.activeElement?.getAttribute('data-testid') ?? '')
  assert.equal(await activeSection(), 'appearance')
  assert.equal(await activeId(), 'settings-tab-appearance')
  for (const key of ['ArrowRight', 'ArrowDown', 'ArrowLeft', 'ArrowUp', 'Home', 'End']) {
    await page.keyboard.press(key)
    assert.equal(await activeSection(), 'appearance', key + ' must not switch settings tabs')
  }

  // Shift+Tab on the first tab reaches Close, and Tab returns.
  await page.keyboard.press('Shift+Tab')
  assert.equal(await page.evaluate(() => document.activeElement?.hasAttribute('data-close')), true)
  await page.keyboard.press('Tab')
  assert.equal(await activeId(), 'settings-tab-appearance')

  // Tab / Shift+Tab switch groups; Enter enters panel content without hijacking form Tab.
  await page.keyboard.press('Tab')
  assert.equal(await activeSection(), 'usage')
  assert.equal(await activeId(), 'settings-tab-usage')
  await page.keyboard.press('Shift+Tab')
  assert.equal(await activeSection(), 'appearance')
  assert.equal(await activeId(), 'settings-tab-appearance')
  await page.keyboard.press('Enter')
  const panel = dialog.getByRole('tabpanel')
  const focused = page.locator(':focus')
  assert.ok(await focused.evaluate(el => !!el.closest('[data-section="appearance"]')), 'Enter should enter panel content')
  const before = await focused.textContent()
  await page.keyboard.press('Tab')
  assert.equal(await activeSection(), 'appearance', 'Tab inside panel must not switch tabs')
  assert.ok(await panel.evaluate(el => el.contains(document.activeElement)))
  assert.notEqual(await focused.textContent(), before, 'Tab inside panel should advance form focus')

  // The fake daemon has plan usage disabled. Enter must still focus the read-only panel.
  await dialog.getByTestId('settings-tab-usage').click()
  await panel.locator('input:disabled').first().waitFor()
  await page.keyboard.press('Enter')
  assert.ok(await panel.evaluate(el => el === document.activeElement))
  await page.keyboard.press('Shift+Tab')
  assert.equal(await activeId(), 'settings-tab-usage')

  // Walk Tab all the way across tabs; on the last tab, Tab flows naturally into panel content.
  await dialog.getByTestId('settings-tab-appearance').click()
  const tabIds = ['appearance', 'usage', 'backend-tools', 'delegates', 'plugins', 'connection']
  for (let i = 1; i < tabIds.length; i++) {
    await page.keyboard.press('Tab')
    assert.equal(await activeSection(), tabIds[i])
  }
  await page.keyboard.press('Tab')
  assert.equal(await activeSection(), 'connection')
  assert.ok(await page.evaluate(() => !!document.activeElement?.closest('[data-section="connection"]')), 'last tab Tab must flow into panel')

  // Desktop split alignment across all groups: heading aligns vertically with first tab, symmetric divider gaps.
  for (const id of tabIds) {
    await dialog.getByTestId('settings-tab-' + id).click()
    await dialog.locator(`[data-section="${id}"]`).waitFor()
    const metrics = await dialog.evaluate((root) => {
      const nav = root.querySelector('[role="tablist"]')
      const firstTab = nav.querySelector('[role="tab"]').getBoundingClientRect()
      const panel = root.querySelector('[role="tabpanel"]')
      const h3 = panel.querySelector('h3').getBoundingClientRect()
      const gapLeft = parseFloat(getComputedStyle(nav).paddingRight)
      const gapRight = panel.getBoundingClientRect().left - nav.getBoundingClientRect().right
      return {
        overflowX: root.scrollWidth - root.clientWidth,
        panelOverflowX: panel.scrollWidth - panel.clientWidth,
        centerDelta: Math.abs((h3.top + h3.height / 2) - (firstTab.top + firstTab.height / 2)),
        gapDelta: Math.abs(gapLeft - gapRight),
      }
    })
    assert.ok(metrics.overflowX <= 0 && metrics.panelOverflowX <= 0, id + ' overflow: ' + JSON.stringify(metrics))
    assert.ok(metrics.centerDelta <= 1, id + ' heading misaligned with nav: ' + JSON.stringify(metrics))
    assert.ok(metrics.gapDelta <= 1, id + ' asymmetric split divider: ' + JSON.stringify(metrics))
  }
  await shot(page, 'settings-desktop-aligned')

  // Subagents: parent back button, current group tab, and Cancel exit cleanly with draft protection.
  await dialog.getByTestId('settings-tab-delegates').click()
  const delegatesPanel = dialog.locator('[data-section="delegates"]')
  await delegatesPanel.getByRole('button', { name: /Add profile|添加配置/ }).click()
  await delegatesPanel.locator('[name="backend"]').waitFor()
  await shot(page, 'settings-desktop-delegates-editor')
  await delegatesPanel.getByTestId('delegates-back').click()
  await delegatesPanel.locator('form').waitFor({ state: 'detached' })

  await delegatesPanel.getByRole('button', { name: /Add profile|添加配置/ }).click()
  await delegatesPanel.locator('form').waitFor()
  await dialog.getByTestId('settings-tab-delegates').click()
  await delegatesPanel.locator('form').waitFor({ state: 'detached' })

  await delegatesPanel.getByRole('button', { name: /Add profile|添加配置/ }).click()
  await delegatesPanel.locator('[name="name"]').fill('draft-guard')
  for (const attempt of [
    () => delegatesPanel.getByTestId('delegates-back').click(),
    () => dialog.getByTestId('settings-tab-delegates').click(),
    () => delegatesPanel.getByRole('button', { name: /^(Cancel|取消)$/ }).click(),
  ]) {
    await attempt()
    await page.getByTestId('confirm-yes').waitFor()
    await page.getByTestId('confirm-cancel').click()
    assert.equal(await delegatesPanel.locator('[name="name"]').inputValue(), 'draft-guard')
  }
  await dialog.getByTestId('settings-tab-delegates').focus()
  await page.keyboard.press('Tab')
  await page.getByTestId('confirm-yes').click()
  assert.equal(await activeSection(), 'plugins')

  // All groups fit on phones; the active tab scrolls into view on short screens.
  for (const viewport of [{ width: 768, height: 400 }, { width: 320, height: 480 }, { width: 390, height: 844 }]) {
    await page.setViewportSize(viewport)
    await dialog.getByTestId('settings-tab-appearance').click()
    for (const id of tabIds) {
      if (id !== 'appearance') await page.keyboard.press('Tab')
      await dialog.locator(`[data-section="${id}"]`).waitFor()
      await afterLayout(page)
      const fits = await dialog.evaluate(root => {
        const panel = root.querySelector('[role="tabpanel"]')
        const nav = root.querySelector('[role="tablist"]').getBoundingClientRect()
        const tab = root.querySelector('[aria-selected="true"]').getBoundingClientRect()
        return root.scrollWidth <= root.clientWidth && panel.scrollWidth <= panel.clientWidth &&
          tab.left >= nav.left - 1 && tab.right <= nav.right + 1 && tab.top >= nav.top - 1 && tab.bottom <= nav.bottom + 1
      })
      assert.ok(fits, `${id} content or active tab clipped at ${viewport.width}px`)
    }
  }
  await dialog.getByTestId('settings-tab-delegates').click()
  await delegatesPanel.getByRole('button', { name: /Add profile|添加配置/ }).click()
  await delegatesPanel.locator('[name="backend"]').waitFor()
  await shot(page, 'settings-mobile-delegates-editor')
  const mobileScroll = await delegatesPanel.evaluate(el => el.scrollHeight - el.clientHeight)
  assert.ok(mobileScroll <= 0, 'mobile delegates editor clips actions: scrollY=' + mobileScroll)
  await delegatesPanel.getByTestId('delegates-back').click()
  await delegatesPanel.locator('form').waitFor({ state: 'detached' })

  assert.deepEqual(errors, [])
})

test('settings: keep focus in the active dialog, including cancelled switches and IME Escape', async t => {
  const { context, page, errors } = await site.open({ width: 390, height: 844 })
  t.after(() => context.close())
  await page.getByTestId('empty-session').waitFor({ timeout: 15000 })
  const dialog = await openSettings(page)
  const focusIn = locator => locator.evaluate(el => el.contains(document.activeElement))
  const settings = page.getByRole('dialog').first()
  await settings.locator('[data-close]').focus()
  await page.keyboard.press('Shift+Tab')
  assert.ok(await focusIn(dialog), 'Shift+Tab from Close should wrap into the settings panel')
  await dialog.getByTestId('settings-tab-delegates').click()
  await dialog.getByRole('button', { name: /Add profile|添加配置/ }).click()
  const field = dialog.locator('[name="description"]')
  await field.fill('这份草稿不能丢')
  await dialog.getByTestId('settings-tab-appearance').click()
  const confirm = page.getByRole('dialog').last()
  await page.getByTestId('confirm-yes').focus()
  await page.keyboard.press('Tab')
  assert.ok(await focusIn(confirm), 'Tab from Discard should stay in the confirmation')
  await page.keyboard.press('Shift+Tab')
  assert.ok(await focusIn(page.getByTestId('confirm-yes')), 'Shift+Tab from Close should return to Discard')
  await page.getByTestId('confirm-cancel').click()
  assert.ok(await focusIn(dialog.getByTestId('settings-tab-delegates')), 'return to the selected group')

  await field.focus()
  await page.keyboard.press('Escape')
  await page.getByTestId('confirm-cancel').click()
  assert.ok(await focusIn(field), 'cancelling Escape should return to the field')
  for (const options of [{ isComposing: true }, { keyCode: 229 }]) {
    await field.dispatchEvent('keydown', { key: 'Escape', ...options })
    assert.equal(await field.count(), 1, 'IME Escape must not close settings')
    assert.equal(await page.getByTestId('confirm-yes').count(), 0)
  }
  assert.equal(await field.inputValue(), '这份草稿不能丢')

  await page.setViewportSize({ width: 320, height: 480 })
  const name = dialog.locator('[name="name"]')
  await name.fill('drat')
  await page.keyboard.press('ArrowLeft')
  await page.keyboard.type('f')
  assert.equal(await name.inputValue(), 'draft')
  await page.keyboard.press('Tab')
  assert.ok(await focusIn(field))
  await page.keyboard.press('End')
  await page.keyboard.press('Enter')
  await page.keyboard.insertText('检查变更')
  await name.focus()
  await name.dispatchEvent('keydown', { key: 'Enter', isComposing: true })
  assert.ok(await focusIn(name), 'IME Enter must not advance focus')
  await page.keyboard.press('Enter')
  assert.ok(await focusIn(field), 'Enter in Name should advance to Description, not save the draft')
  await dialog.locator('button[type="submit"]').click()
  const edit = dialog.locator('[data-profile="draft"]')
  await edit.waitFor()
  await page.keyboard.press('Escape')
  await dialog.waitFor({ state: 'detached' })
  await openSettings(page)
  await dialog.getByTestId('settings-tab-delegates').click()
  await edit.click()
  assert.equal(await name.inputValue(), 'draft')
  assert.equal(await field.inputValue(), '这份草稿不能丢\n检查变更')
  await shot(page, 'settings-short-delegates')
  assert.deepEqual(errors, [])
})
