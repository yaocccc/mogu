import { test } from 'node:test'
import assert from 'node:assert/strict'
import { launch, pairPage, serve, shot } from './helpers.mjs'

// Headless Chromium has no on-screen keyboard. Keep the layout viewport
// intact, and simulate the visual viewport resizing or being panned by iOS.
function viewport(page, height, offsetTop, scale = 1) {
  return page.evaluate(({ height, offsetTop, scale }) => {
    const changed = height !== visualViewport.height
    for (const [name, value] of Object.entries({ height, offsetTop, scale })) {
      Object.defineProperty(visualViewport, name, { value, configurable: true })
    }
    visualViewport.dispatchEvent(new Event(changed ? 'resize' : 'scroll'))
  }, { height, offsetTop, scale })
}

test('phone keyboard, visual panning, pinch and safe area: shell, drawer, modal and popover', async t => {
  const server = await serve()
  t.after(() => server.close())
  const browser = await launch()
  t.after(() => browser.close())
  const context = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true })
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  const cdp = await context.newCDPSession(page)
  const errors = []
  page.on('pageerror', e => errors.push(String(e)))
  await pairPage(page, server.base)
  const input = page.getByTestId('composer-input')
  await input.tap()
  await input.fill('My draft')
  const shell = page.locator('#app')
  const full = await shell.boundingBox()
  assert.equal(full.height, 844)
  await viewport(page, 340, 0)
  await viewport(page, 340, 54)
  assert.deepEqual(await shell.boundingBox(), { x: 0, y: 54, width: 390, height: 340 })
  const send = await page.getByTestId('send').boundingBox()
  assert.ok(send.y + send.height <= 394 && send.y >= 54)
  await viewport(page, 170, 100, 2)
  assert.deepEqual(await page.getByTestId('send').boundingBox(), send, 'pinch should not reflow the app')
  await viewport(page, 844, 0)
  assert.deepEqual(await shell.boundingBox(), full)
  assert.equal(await input.inputValue(), 'My draft')

  await cdp.send('Emulation.setSafeAreaInsetsOverride', { insets: { top: 24, bottom: 30 } })
  await page.getByTestId('show-sidebar').tap()
  const footer = page.getByTestId('sidebar-footer')
  await footer.waitFor()
  const drawer = await footer.boundingBox()
  assert.equal(drawer.y + drawer.height, 814)
  await page.getByTestId('open-resume').tap()
  const filter = page.getByTestId('resume-filter')
  await filter.tap()
  assert.ok(await filter.evaluate(el => parseFloat(getComputedStyle(el).fontSize) >= 16))
  await viewport(page, 300, 60)
  const dialog = await page.getByRole('dialog').boundingBox()
  assert.ok(dialog.y >= 84 && dialog.y + dialog.height <= 330)
  await page.getByRole('dialog').locator('[data-close]').tap()
  if (await page.getByTestId('hide-sidebar').isVisible()) await page.keyboard.press('Escape')
  await page.getByTestId('connection-status').tap()
  await page.getByTestId('daemon-add').tap()
  await viewport(page, 246, 20)
  const panel = page.locator('[data-side]').filter({ has: page.getByTestId('daemon-panel') })
  const action = page.getByTestId('connect-submit')
  await action.scrollIntoViewIfNeeded()
  const pop = await panel.boundingBox()
  const button = await action.boundingBox()
  assert.ok(pop.y >= 44 && pop.y + pop.height <= 236)
  assert.ok(button.y >= pop.y && button.y + button.height <= pop.y + pop.height)
  console.log('screenshot', await shot(page, 'keyboard-popover'))
  await page.keyboard.press('Escape')
  await page.keyboard.press('Escape')
  await viewport(page, 844, 0)
  await page.setViewportSize({ width: 844, height: 390 })
  await cdp.send('Emulation.setSafeAreaInsetsOverride', { insets: { left: 48, right: 48 } })
  await viewport(page, 390, 0)
  const landscape = await shell.boundingBox()
  assert.equal(landscape.x, 48)
  assert.equal(landscape.width, 748)
  await input.tap()
  await input.fill('A longer draft\n'.repeat(12))
  await viewport(page, 144, 0)
  await page.waitForFunction(() => {
    const r = document.querySelector('[data-testid="send"]').getBoundingClientRect()
    return r.top >= 0 && r.bottom <= 144
  })
  assert.deepEqual(errors, [])
})
