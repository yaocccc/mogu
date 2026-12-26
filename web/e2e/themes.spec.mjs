// Themes and scrollbars against the sandbox daemon (fake Pi): the compact
// theme chooser in settings (a click saves at once, closing keeps it, reload,
// "System" with its own light and dark themes), one screenshot of the
// main screen per theme, and the thin scrollbars of the transcript, the
// sidebar and a code block.
import { after, test } from 'node:test'
import assert from 'node:assert/strict'
import { join } from 'node:path'
import { chromium } from 'playwright-core'
import { browserFixture, closeSettings, env, open, pickTheme, RoutedWire, send, shot, waitForPalette } from './helpers.mjs'

const site = browserFixture()

// Keep in step with src/styles/themes.ts.
const THEMES = [
  'light', 'dark', 'github-light', 'catppuccin-latte', 'solarized-light', 'gruvbox-light', 'rose-pine-dawn',
  'tokyo-night', 'catppuccin-mocha', 'one-dark', 'github-dark', 'dracula', 'nord', 'gruvbox-dark', 'solarized-dark', 'rose-pine',
]

const html = (page) => page.evaluate(() => ({ theme: document.documentElement.dataset.theme, palette: document.documentElement.dataset.palette }))

async function useTheme(page, id) {
  await pickTheme(page, id)
  await waitForPalette(page, id)
}

async function openSettings(page) {
  await send(page, '/setting')
  const grid = page.getByTestId('theme-grid')
  await grid.waitFor({ timeout: 5000 })
  return grid
}

/** chat sends a message and waits for the fixture reply. */
async function chat(page, text) {
  await send(page, text)
  await page.locator('[data-role="user"]', { hasText: text }).first().waitFor({ timeout: 15000 })
  await page.getByTestId('transcript').getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
}

/** appearanceFits: the whole Appearance section is visible in the dialog without scrolling. */
async function appearanceFits(page) {
  return page.locator('[data-section="appearance"]').evaluate((sec) => {
    let box = sec.parentElement
    while (box && !(box.scrollHeight > box.clientHeight && /auto|scroll/.test(getComputedStyle(box).overflowY))) box = box.parentElement
    const r = sec.getBoundingClientRect()
    const v = box ? box.getBoundingClientRect() : { top: 0, bottom: innerHeight }
    return { ok: r.top >= v.top - 1 && r.bottom <= v.bottom + 1, top: r.top, bottom: r.bottom, viewTop: v.top, viewBottom: v.bottom }
  })
}

test('the theme chooser is compact, saves each click at once, and System follows the OS', async () => {
  const { context, page, errors } = await site.open()
  assert.deepEqual(await html(page), { theme: 'system', palette: 'light' })

  let grid = await openSettings(page)
  // Compact: the whole chooser stays short (it was 586px as a card grid)
  // and the Appearance section fits in the dialog at 1440×900.
  const size = await grid.boundingBox()
  console.log('theme chooser height', Math.round(size.height))
  assert.ok(size.height <= 400, 'theme chooser is ' + size.height + 'px tall')
  // Every theme is laid out: the list has no scrolling of its own.
  const list = await page.getByTestId('theme-list').evaluate((el) => ({ over: el.scrollHeight - el.clientHeight, flow: getComputedStyle(el).overflowY }))
  assert.ok(list.over <= 0 && list.flow === 'visible', 'theme list scrolls: ' + JSON.stringify(list))
  // Four to a row, no group headings, and no name is cut.
  const cells = await page.getByTestId('theme-list').locator('[role="radio"]').evaluateAll((els) => els.map((el) => {
    const r = el.getBoundingClientRect()
    const n = el.querySelector('[data-testid="theme-name"]')
    return { top: Math.round(r.top), cut: n.scrollWidth - n.clientWidth }
  }))
  assert.equal(cells.filter((c) => c.top === cells[0].top).length, 4, 'four themes per row')
  assert.ok(cells.every((c) => c.cut <= 0), 'a theme name is cut: ' + JSON.stringify(cells))
  assert.equal(await page.getByTestId('theme-list').locator('[role="group"]').count(), 0, 'no light/dark groups')
  const fits = await appearanceFits(page)
  assert.ok(fits.ok, 'appearance needs scrolling: ' + JSON.stringify(fits))
  assert.equal(await grid.getByRole('radio').count(), THEMES.length + 1)
  // One tab stop; arrow keys move and apply.
  assert.equal(await grid.locator('[role="radio"][tabindex="0"]').count(), 1)
  await grid.locator('[data-theme-option="system"]').focus()
  await page.keyboard.press('ArrowRight')
  assert.deepEqual(await html(page), { theme: 'light', palette: 'light' })
  await page.keyboard.press('End')
  assert.deepEqual(await html(page), { theme: THEMES[THEMES.length - 1], palette: THEMES[THEMES.length - 1] })
  assert.equal(await page.evaluate(() => document.activeElement?.getAttribute('data-theme-option')), THEMES[THEMES.length - 1])
  await page.keyboard.press('Home')
  assert.deepEqual(await html(page), { theme: 'system', palette: 'light' })
  // Pointing at a theme never changes the colours; only a click or the keys do.
  await grid.locator('[data-theme-option="gruvbox-light"]').hover()
  await page.waitForTimeout(400)
  assert.deepEqual(await html(page), { theme: 'system', palette: 'light' }, 'hover must not preview')
  await page.mouse.move(5, 5)
  for (const id of THEMES) assert.equal(await grid.locator(`[data-theme-option="${id}"] [data-palette="${id}"]`).count(), 1, 'swatch ' + id)
  await grid.locator('[data-theme-option="nord"]').click()
  assert.deepEqual(await html(page), { theme: 'nord', palette: 'nord' })
  await waitForPalette(page, 'nord')
  assert.equal(await grid.locator('[data-theme-option="nord"]').getAttribute('aria-checked'), 'true')
  const nordGrid = await shot(page, 'themes-settings-nord')
  // A click saves at once: there is no Cancel or Done, and closing keeps it.
  assert.equal(await page.getByTestId('settings-cancel').count(), 0)
  assert.equal(await page.getByTestId('settings-done').count(), 0)
  assert.equal(await page.evaluate(() => localStorage.getItem('mogu.web.v1:pref:theme')), '"nord"')
  await closeSettings(page)
  assert.deepEqual(await html(page), { theme: 'nord', palette: 'nord' })

  grid = await openSettings(page)
  await grid.locator('[data-theme-option="light"]').click()
  await waitForPalette(page, 'light')
  const lightGrid = await shot(page, 'themes-settings-light')
  await grid.locator('[data-theme-option="dracula"]').click()
  await closeSettings(page)
  await page.reload()
  await page.getByTestId('composer-input').waitFor({ timeout: 15000 })
  assert.deepEqual(await html(page), { theme: 'dracula', palette: 'dracula' })

  // System, with its own light and dark themes.
  grid = await openSettings(page)
  await grid.locator('[data-theme-option="system"]').click()
  await page.getByTestId('system-light').selectOption('github-light')
  await page.getByTestId('system-dark').selectOption('gruvbox-dark')
  assert.deepEqual(await html(page), { theme: 'system', palette: 'github-light' })
  await page.emulateMedia({ colorScheme: 'dark' })
  await waitForPalette(page, 'gruvbox-dark')
  const systemDark = await shot(page, 'themes-settings-system-dark')
  await closeSettings(page)
  await page.reload()
  await page.getByTestId('composer-input').waitFor({ timeout: 15000 })
  assert.deepEqual(await html(page), { theme: 'system', palette: 'gruvbox-dark' })
  await page.emulateMedia({ colorScheme: 'light' })
  await waitForPalette(page, 'github-light')

  // Phone: two columns of chips, touch targets at least 36px tall, no sideways overflow.
  await page.setViewportSize({ width: 390, height: 844 })
  grid = await openSettings(page)
  await grid.locator('[data-theme-option="catppuccin-mocha"]').scrollIntoViewIfNeeded()
  const box = await page.getByTestId('settings').evaluate((el) => ({ scroll: el.scrollWidth - el.clientWidth }))
  assert.ok(box.scroll <= 0, 'settings overflow sideways on a phone')
  const heights = await grid.locator('[role="radio"]').evaluateAll((els) => els.map((el) => el.getBoundingClientRect().height))
  assert.ok(heights.every((h) => h >= 36), 'touch targets: ' + heights.join(','))
  const phoneSize = await grid.boundingBox()
  console.log('theme chooser height on a phone', Math.round(phoneSize.height))
  assert.ok(phoneSize.height <= 560, 'phone theme chooser is ' + phoneSize.height + 'px tall')
  const phoneLight = await shot(page, 'themes-settings-phone-light')
  await grid.locator('[data-theme-option="catppuccin-mocha"]').click()
  await waitForPalette(page, 'catppuccin-mocha')
  const phone = await shot(page, 'themes-settings-phone-mocha')
  await closeSettings(page)
  assert.deepEqual(await html(page), { theme: 'catppuccin-mocha', palette: 'catppuccin-mocha' })
  assert.deepEqual(errors, [])
  console.log('screenshots', lightGrid, nordGrid, systemDark, phoneLight, phone)
  await context.close()
})

test('every theme: the main screen', async () => {
  const { context, page, errors } = await site.open()
  await chat(page, 'theme tour')
  const backgrounds = new Set()
  for (const id of THEMES) {
    await useTheme(page, id)
    const look = await page.evaluate(() => {
      const s = getComputedStyle(document.documentElement)
      const logo = document.querySelector('[data-testid="project-button"] svg use, [data-testid="project-setup"] svg use')
      const accent = document.createElement('span').style
      accent.color = s.getPropertyValue('--mg-accent').trim()
      const icon = document.querySelector('link[rel="icon"]').href
      return {
        bg: getComputedStyle(document.body).backgroundColor, hl: s.getPropertyValue('--mg-hl-keyword').trim(),
        scroll: s.getPropertyValue('--mg-scroll').trim(), logo: getComputedStyle(logo).fill, accent: accent.color,
        drawn: logo.getBBox().width > 0, favicon: decodeURIComponent(icon).includes(s.getPropertyValue('--mg-accent').trim()),
      }
    })
    assert.ok(look.hl && look.scroll, id + ' tokens')
    assert.ok(look.drawn && look.favicon, id + ' project mark and tinted favicon')
    assert.equal(look.logo, look.accent, id + ' project logo follows the palette')
    backgrounds.add(look.bg)
    await shot(page, 'theme-' + id)
  }
  assert.equal(backgrounds.size, THEMES.length, 'each theme has its own background')
  assert.deepEqual(errors, [])
  console.log('screenshots', join(env.shots, 'theme-*.png'))
  await context.close()
})

test('thin scrollbars: transcript, sidebar and a code block, light and dark, phone', async () => {
  // Headless Chromium hides scrollbars by default; show them here.
  const visible = await chromium.launch({ headless: true, executablePath: process.env.MOGU_CHROMIUM || undefined, ignoreDefaultArgs: ['--hide-scrollbars'] })
  after(() => visible.close())
  // Seed history before opening the browser, using the fresh draft's default
  // project and first available route. RoutedWire.submit waits for completion.
  const wire = new RoutedWire()
  try {
    await wire.connect()
    const { defaultCwd: cwd } = await wire.call('daemon.info', {})
    const { routes } = await wire.call('models.preview', { cwd })
    const { routeId } = routes.find(route => route.available)
    for (let i = 1; i <= 9; i++) {
      const { session } = await wire.call('session.new', { cwd, routeId })
      wire.target = { session: session.session, routeId }
      await wire.submit('scroll ' + i)
    }
  } finally {
    wire.close()
  }
  const { context, page, errors } = await open(visible, site.base, { width: 1280, height: 480 }, { clock: true })
  await chat(page, 'scroll 10')
  await page.getByTestId('recent-load-more').click()
  await page.getByTestId('history-row').nth(9).waitFor()
  // The fixture conversation has a code block; give it a line too long to
  // fit (DOM only, for the picture) and scroll it a little sideways.
  const pre = page.getByTestId('transcript').locator('.md pre').first()
  await pre.evaluate((el) => {
    const code = el.querySelector('code')
    if (code) code.textContent = 'short line\n' + 'a_long_line_that_needs_scrolling '.repeat(12) + '\nend'
    el.scrollLeft = 160
    el.scrollIntoView({ block: 'center' })
  })
  const sizes = await page.evaluate(() => {
    const transcript = document.querySelector('[data-testid="transcript"]')
    const list = document.querySelector('[data-testid="recent-list"]')
    const code = document.querySelector('[data-testid="transcript"] .md pre')
    return {
      transcript: transcript.offsetWidth - transcript.clientWidth,
      sidebar: list ? list.offsetWidth - list.clientWidth : -1,
      code: code.offsetHeight - code.clientHeight - (parseFloat(getComputedStyle(code).borderTopWidth) + parseFloat(getComputedStyle(code).borderBottomWidth)),
    }
  })
  assert.deepEqual(sizes, { transcript: 0, sidebar: 0, code: 0 }, 'no scrollbar gutters')
  const indicator = page.getByTestId('scroll-indicators')
  // Expire only the setup scrolls' hold, before measuring any real scroll.
  await page.clock.fastForward(3000)
  for (const [scroller, axis] of [
    [page.getByTestId('recent-list'), 'y'],
    [page.getByTestId('transcript'), 'y'],
    [pre, 'x'],
  ]) {
    await indicator.waitFor({ state: 'detached', timeout: 5000 })
    const size = () => scroller.evaluate(el => [el.clientWidth, el.clientHeight])
    const before = await size()
    // Freeze before the real scroll so the entire vertical hold is measurable.
    const hold = axis === 'y' ? 2700 : 0
    if (hold) await page.clock.pauseAt(new Date(await page.evaluate(() => Date.now() + 1000)))
    await scroller.evaluate((el, axis) => {
      if (axis === 'x') el.scrollLeft = el.scrollLeft ? 0 : el.scrollWidth
      else el.scrollTop = el.scrollTop ? 0 : el.scrollHeight
    }, axis)
    await indicator.waitFor({ timeout: 3000 })
    const thumb = await indicator.locator('div').first().boundingBox()
    assert.equal(axis === 'x' ? thumb.height : thumb.width, 3)
    assert.deepEqual(await size(), before)
    if (hold) {
      await page.clock.runFor(hold)
      const shown = await indicator.evaluateAll(([el]) => el?.checkVisibility({ opacityProperty: true, visibilityProperty: true }))
      assert.ok(shown, 'sidebar and transcript stay visible for at least 2700ms')
      await page.clock.resume()
    }
    // Let the browser render the fade within the remaining time budget.
    await indicator.waitFor({ state: 'detached', timeout: axis === 'x' ? 2000 : 5000 - hold })
    assert.deepEqual(await size(), before)
  }
  const shots = []
  for (const theme of ['light', 'dark', 'nord', 'gruvbox-light']) {
    await useTheme(page, theme)
    shots.push(await shot(page, 'scrollbars-' + theme))
    if (env.shots) await pre.screenshot({ path: join(env.shots, 'scrollbars-code-' + theme + '.png') })
  }
  await page.setViewportSize({ width: 390, height: 844 })
  for (const theme of ['light', 'dark']) {
    await useTheme(page, theme)
    shots.push(await shot(page, 'scrollbars-phone-' + theme))
  }
  assert.deepEqual(errors, [])
  console.log('screenshots', ...shots)
  await context.close()
})

