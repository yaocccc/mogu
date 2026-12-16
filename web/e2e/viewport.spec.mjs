import { test } from 'node:test'
import assert from 'node:assert/strict'
import { launch, pairPage, serve, shot } from './helpers.mjs'
import { routeRPC } from './rpc.mjs'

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

test('phone: scrolling past a long transcript with deferred history never scrolls the shell', async t => {
  const server = await serve()
  t.after(() => server.close())
  const browser = await launch()
  t.after(() => browser.close())
  const context = await browser.newContext({ viewport: { width: 390, height: 650 }, isMobile: true, hasTouch: true })
  const page = await context.newPage()
  page.setDefaultTimeout(10000)
  await pairPage(page, server.base)
  const input = page.getByTestId('composer-input')
  await input.fill('Viewport history fixture')
  await page.getByTestId('send').tap()
  await page.getByText('Fixture prompt completed').first().waitFor()

  // Keep a placeholder well above the visible history, but within the non-lazy tail.
  await routeRPC(context, server.base, () => ({
    response(f) {
      if (!f.result?.meta || !Array.isArray(f.result.items)) return
      f.result.itemBase = 0
      f.result.items = [
        { id: 'before', role: 'user', text: 'Earlier line\n'.repeat(120) },
        { id: 'pending', role: 'user', deferredBytes: 1234 },
        { id: 'after', role: 'user', text: 'Later line\n'.repeat(120) },
      ]
      return f
    },
  }))
  await page.reload()
  const transcript = page.getByTestId('transcript')
  await transcript.getByTestId('history-deferred').waitFor({ state: 'attached' })
  const scroller = await transcript.elementHandle()
  const atBottom = el => el.scrollHeight - el.scrollTop - el.clientHeight <= 1
  await page.waitForFunction(atBottom, scroller)
  await page.mouse.move(190, 200)
  await page.mouse.wheel(0, -200)
  await page.getByTestId('latest').waitFor()
  await page.mouse.wheel(0, 200)
  await page.waitForFunction(atBottom, scroller)
  await page.mouse.wheel(0, 250) // should not chain to a second scrollbar

  for (const [height, top] of [[650, 0], [340, 54], [650, 0]]) {
    await viewport(page, height, top)
    const layout = await transcript.evaluate(async el => {
      await new Promise(requestAnimationFrame)
      const main = el.closest('main')
      return {
        page: window.scrollY, main: main.scrollTop, overflow: main.scrollHeight - main.clientHeight,
        header: main.querySelector('header').getBoundingClientRect().top,
        composer: main.querySelector('[data-testid="composer"]').getBoundingClientRect().bottom,
      }
    })
    assert.deepEqual(layout, { page: 0, main: 0, overflow: 0, header: top, composer: top + height })
  }
})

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
  await filter.waitFor()
  assert.equal(await filter.evaluate(el => el === document.activeElement), false)
  await filter.tap()
  assert.equal(await filter.evaluate(el => el === document.activeElement), true)
  assert.ok(await filter.evaluate(el => parseFloat(getComputedStyle(el).fontSize) >= 16))
  await viewport(page, 300, 60)
  const dialog = await page.getByRole('dialog').boundingBox()
  assert.ok(dialog.y >= 84 && dialog.y + dialog.height <= 330)
  await page.getByRole('dialog').locator('[data-close]').tap()
  if (await page.getByTestId('hide-sidebar').isVisible()) await page.keyboard.press('Escape')
  await page.getByTestId('header-menu').tap()
  await page.getByTestId('header-menu-daemon').tap()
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
