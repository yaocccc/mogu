// Dashboard, settings and help against the sandbox daemon (fake Pi).
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { browserFixture, sidebarAction, startDraft, closeSettings, pickTheme, send, sendSettled, shot } from './helpers.mjs'

const site = browserFixture()

const WIDGETS = ['overview', 'meter:build', 'keyboard-shortcuts']

/** Home settings are reachable without a composer. */
async function openSettings(page, group = '') {
  await sidebarAction(page, 'open-settings')
  const dialog = page.getByTestId('settings')
  await dialog.waitFor()
  if (group) await dialog.getByTestId('settings-tab-' + group).click()
  return dialog
}

/** welcome waits for the dashboard heading. */
function welcome(page, text) {
  return page.getByTestId('dashboard-welcome').filter({ hasText: text }).waitFor()
}

async function columns(page) {
  return page.getByTestId('dashboard-grid').evaluate((el) => getComputedStyle(el).gridTemplateColumns.split(' ').filter(Boolean).length)
}

test('Home shows live history without a composer; drafts and conversations do not', async () => {
  const { context, page, errors } = await site.open(undefined, { home: true })
  await page.getByTestId('dashboard').waitFor({ timeout: 15000 })
  for (const id of WIDGETS.filter(id => id !== 'meter:build')) assert.ok(await page.getByTestId('widget-' + id).isVisible(), id + ' missing')
  // The daemon's first snapshot arrives through dashboard.subscribe.
  const overview = page.getByTestId('widget-overview')
  await overview.locator('dt').getByText('Sessions').waitFor({ timeout: 20000 })
  assert.equal(await overview.locator('h3').innerText(), 'Overview')
  assert.equal(await overview.getByTestId('dashboard-date').count(), 1)
  assert.equal(await page.locator('[data-testid^="widget-"]').count(), 2)
  const heatmap = overview.getByTestId('heatmap')
  const days = await heatmap.locator('[data-day]').count()
  assert.equal(Math.ceil(days / 7), 36, 'wide heatmap shows 36 weeks')
  assert.ok(await overview.getByText('Last 36 weeks').isVisible())
  assert.equal((await overview.boundingBox()).width, (await page.getByTestId('dashboard-grid').boundingBox()).width)
  const activity = await heatmap.boundingBox()
  const tokens = await overview.getByTestId('overview-tokens').boundingBox()
  assert.ok(tokens.x > activity.x + activity.width && tokens.y < activity.y, 'token usage sits beside the heatmap')
  const unused = await heatmap.evaluate(el => el.getBoundingClientRect().right - el.lastElementChild.getBoundingClientRect().right)
  assert.ok(unused >= 0 && unused < 19, 'less than one column of unused space')
  assert.equal(await page.getByTestId('widget-worktree').count(), 0)
  assert.equal(await page.locator('[data-testid^="widget-meter:"]').count(), 0, 'no built-in quota widget')
  // Hovering a day names its date and turns.
  const cells = page.locator('[data-testid="heatmap"] [data-day]')
  const last = cells.nth((await cells.count()) - 1)
  const day = await last.getAttribute('data-day')
  await last.hover()
  const tip = page.getByTestId('heatmap-tooltip')
  await tip.waitFor()
  assert.match(await tip.innerText(), new RegExp(day + '.*turn'))
  await heatmap.getByText('Mon', { exact: true }).hover()
  await tip.waitFor({ state: 'hidden', timeout: 2000 })
  assert.ok((await columns(page)) >= 2, 'wide screens use several columns')
  const desktop = await shot(page, 'dashboard-desktop-light')

  assert.equal(await page.getByTestId('composer-input').count(), 0)
  await startDraft(page)
  await page.getByTestId('draft-project').waitFor()
  assert.equal(await page.getByTestId('dashboard').count(), 0)
  assert.ok(await page.getByTestId('composer-input').evaluate(el => el === document.activeElement))
  await sendSettled(page, 'hi')
  assert.equal(await page.getByTestId('dashboard').count(), 0, 'the dashboard stays after the first message')
  await page.getByTestId('open-home').first().click()
  await page.getByTestId('dashboard').waitFor()

  // Help lists the web keys and the registered commands; appearance has no
  // commands of its own, only /setting.
  await startDraft(page)
  await send(page, '/help')
  const help = page.getByTestId('help')
  await help.waitFor()
  const helpText = await help.innerText()
  for (const s of ['Shift+Enter', '/setting', '/help']) assert.ok(helpText.includes(s), 'help lacks ' + s)
  assert.doesNotMatch(helpText, /\/(theme|language|width|sidebar|dashboard)\b/, 'help lists a removed command')
  await page.keyboard.press('Escape')
  await help.waitFor({ state: 'hidden' })
  assert.deepEqual(errors, [])
  console.log('screenshot', desktop)
  await context.close()
})

/** Supply meters with the same dashboard snapshots used for all other cards. */
async function withMeters(viewport, extra = []) {
  const requests = []
  const result = await site.open(viewport, { home: true,
    routeRPC() {
      let subscribe, plugins, info
      return {
        request(f) {
          if (f.method === 'daemon.info') info = f.id
          if (f.method === 'dashboard.subscribe') subscribe = f.id
          if (f.method === 'plugins.list') plugins = f.id
          if (f.method === 'usage.plans' || f.method === 'usage.unsubscribe') requests.push(f.method)
        },
        response(f) {
          if (f.id === info && f.result) {
            f.result.pluginWidgets = [{ kind: 'meter', id: 'build', title: 'Build limits', titleZh: '构建额度' }, ...extra]
            return f
          }
          if (f.id === plugins && f.result) {
            f.result.plugins = [{ id: 'build', name: 'Build', description: 'Build limits', enabled: true, active: true, available: true }]
            return f
          }
          const snapshot = f.event === 'dashboard.changed' ? f.data : f.id === subscribe ? f.result : null
          if (snapshot) {
            snapshot.pluginMeters = [{
              id: 'build', title: 'Build limits', titleZh: '构建额度',
              meters: [{ label: 'Build time', percent: 87, tone: 'danger', resetAt: Date.now() + 3_600_000 }],
            }]
            return f
          }
        },
      }
    },
  })
  const widget = result.page.getByTestId('widget-meter:build')
  await widget.getByText('Build limits').waitFor({ timeout: 15000 })
  assert.equal(await widget.locator('.text-danger').innerText(), '87%')
  assert.equal(await widget.locator('.bg-danger').evaluate(e => e.style.width), '87%')
  assert.deepEqual(requests, [])
  return result
}

test('language and theme apply and save at once, closing keeps them, a reload too', async () => {
  const { context, page, errors } = await withMeters()
  await page.getByTestId('dashboard').waitFor({ timeout: 15000 })
  let dialog = await openSettings(page)
  await dialog.getByRole('radio', { name: '简体中文' }).click()
  await welcome(page, '安静的工作空间。') // previewed behind the dialog
  await dialog.getByRole('radio', { name: 'Mogu Dark', exact: true }).click()
  assert.equal(await page.evaluate(() => document.documentElement.dataset.theme), 'dark')
  // Hide a widget and move the build meter to the top.
  assert.equal(await dialog.getByTestId('settings-plugins').count(), 0)
  await dialog.getByRole('tab', { name: '首页' }).click()
  const section = page.getByTestId('settings-dashboard')
  await section.locator('[data-widget="keyboard-shortcuts"] input[type="checkbox"]').uncheck()
  const up = section.locator('[data-widget="meter:build"] [data-testid="move-up"]')
  while (await up.isEnabled()) await up.click()
  const meters = section.locator('[data-widget="meter:build"] input[type="checkbox"]')
  await meters.uncheck()
  await page.getByTestId('widget-meter:build').waitFor({ state: 'hidden' })
  await meters.check()
  await page.getByTestId('widget-meter:build').getByText('构建额度').waitFor()
  // The local plugin switch and the layout control share a single preference.
  await dialog.getByRole('tab', { name: '插件' }).click()
  const plugin = dialog.locator('[data-plugin="build"]')
  const local = plugin.locator('[data-meter-toggle]')
  await local.uncheck()
  await page.getByTestId('widget-meter:build').waitFor({ state: 'hidden' })
  assert.ok(await plugin.locator('[data-plugin-toggle]').isChecked())
  await local.check()
  await page.getByTestId('widget-meter:build').getByText('构建额度').waitFor()
  await dialog.getByTestId('settings-tab-dashboard').click()
  assert.ok(await meters.isChecked())
  assert.equal(await plugin.count(), 0)
  // Nothing to confirm: no Cancel or Done, the × only closes.
  assert.equal(await dialog.getByTestId('settings-cancel').count(), 0)
  assert.equal(await dialog.getByTestId('settings-done').count(), 0)
  assert.equal(await dialog.getByRole('button', { name: /^(Cancel|Done|取消|完成)$/ }).count(), 0)
  await closeSettings(page)

  await page.reload()
  await page.getByTestId('dashboard').waitFor({ timeout: 15000 })
  assert.equal(await page.evaluate(() => document.documentElement.dataset.theme), 'dark')
  await welcome(page, '安静的工作空间。')
  assert.equal(await page.getByTestId('widget-keyboard-shortcuts').count(), 0)
  await page.getByTestId('widget-meter:build').getByText('构建额度').waitFor()
  const first = await page.locator('[data-testid^="widget-"]').first().getAttribute('data-testid')
  assert.equal(first, 'widget-meter:build')
  assert.equal(await page.getByTestId('widget-overview').locator('h3').innerText(), '概览')
  await page.getByTestId('widget-overview').locator('dt').getByText('会话').waitFor({ timeout: 20000 })
  const dark = await shot(page, 'dashboard-desktop-dark')

  // Esc closes too, and keeps what was just chosen.
  dialog = await openSettings(page)
  await dialog.getByRole('radio', { name: 'English' }).click()
  // Exact: other themes are named "GitHub Light", "Solarized Light" …
  await dialog.getByRole('radio', { name: 'Mogu Light', exact: true }).click()
  await welcome(page, 'A quiet place to work.')
  await page.keyboard.press('Escape')
  await dialog.waitFor({ state: 'hidden' })
  await welcome(page, 'A quiet place to work.')
  assert.equal(await page.evaluate(() => document.documentElement.dataset.theme), 'light')
  await page.reload()
  await welcome(page, 'A quiet place to work.')
  assert.equal(await page.evaluate(() => document.documentElement.dataset.theme), 'light')
  assert.deepEqual(errors, [])
  console.log('screenshot', dark)
  await context.close()
})

test('phone width: one column, light and dark', async () => {
  const { context, page, errors } = await site.open({ width: 390, height: 844 }, { home: true })
  await page.getByTestId('dashboard').waitFor({ timeout: 15000 })
  const overview = page.getByTestId('widget-overview')
  await overview.locator('dt').getByText('Sessions').waitFor({ timeout: 20000 })
  assert.equal(await columns(page), 1)
  const heatmap = overview.getByTestId('heatmap')
  const activity = await heatmap.boundingBox()
  const tokens = await overview.getByTestId('overview-tokens').boundingBox()
  assert.ok(tokens.y > activity.y + activity.height, 'token usage follows the heatmap on phones')
  const days = await heatmap.locator('[data-day]').count()
  assert.equal(Math.ceil(days / 7), 36, 'phone keeps all 36 weeks')
  const tile = await heatmap.locator('[data-day]').first().boundingBox()
  assert.ok(Math.abs(tile.width - tile.height) < 1, 'heatmap tiles stay square')
  const second = await heatmap.locator('[data-day]').nth(1).boundingBox()
  const nextWeek = await heatmap.locator('[data-day]').nth(7).boundingBox()
  assert.ok(Math.abs(second.y - tile.y - (nextWeek.x - tile.x)) < 1, 'even row and column spacing')
  assert.ok(await overview.getByText('Last 36 weeks').isVisible())
  const overflow = await page.getByTestId('home').evaluate((el) => el.scrollWidth - el.clientWidth)
  assert.ok(overflow <= 0, 'horizontal overflow: ' + overflow)
  const light = await shot(page, 'dashboard-mobile-light')
  await pickTheme(page, 'dark')
  assert.equal(await page.evaluate(() => document.documentElement.dataset.theme), 'dark')
  await page.setViewportSize({ width: 320, height: 844 })
  // Let the settings drawer finish sliding off the overview before the screenshot.
  await page.locator('aside[aria-hidden]').waitFor({ state: 'hidden' })
  assert.ok(await overview.evaluate((el) => el.scrollWidth <= el.clientWidth), '320px overview fits')
  const darkTile = await heatmap.locator('[data-day]').first().boundingBox()
  assert.ok(Math.abs(darkTile.width - darkTile.height) < 1, 'narrow heatmap tiles stay square')
  assert.equal(Math.ceil((await heatmap.locator('[data-day]').count()) / 7), 36)
  const dark = await shot(page, 'dashboard-mobile-dark')
  assert.deepEqual(errors, [])
  console.log('screenshots', light, dark)
  await context.close()
})

/** order reads the settings list's widget order. */
function order(section) {
  return section.locator('[data-widget]').evaluateAll((els) => els.map((el) => el.getAttribute('data-widget')))
}

/** centre of an element's box. */
async function centre(loc) {
  const b = await loc.boundingBox()
  return { x: b.x + b.width / 2, y: b.y + b.height / 2 }
}

test('settings: drag widgets to reorder with mouse and touch; Esc cancels a drag, every drop is saved', async () => {
  const { context, page, errors } = await withMeters()
  await page.getByTestId('dashboard').waitFor({ timeout: 15000 })
  let dialog = await openSettings(page, 'dashboard')
  const section = page.getByTestId('settings-dashboard')
  await section.scrollIntoViewIfNeeded()
  assert.deepEqual(await order(section), WIDGETS)
  const grip = (id) => section.locator(`[data-widget="${id}"] [data-testid="drag-handle"]`)

  // Mouse: drag the build meter above Overview; mid-drag the row floats and a slot shows.
  const from = await centre(grip('meter:build'))
  const to = await centre(section.locator('[data-widget="overview"]'))
  await page.mouse.move(from.x, from.y)
  await page.mouse.down()
  for (let i = 1; i <= 12; i++) await page.mouse.move(from.x, from.y + ((to.y - 8 - from.y) * i) / 12)
  assert.equal(await section.locator('[data-dragging="true"]').getAttribute('data-widget'), 'meter:build')
  assert.equal(await page.getByTestId('drop-slot').count(), 1)
  const selected = await page.evaluate(() => String(window.getSelection()))
  assert.equal(selected, '', 'text got selected while dragging')
  await page.waitForTimeout(250) // let the other rows finish moving
  const midDrag = await shot(page, 'dashboard-drag-desktop-light')
  await page.mouse.up()
  const moved = await order(section)
  assert.deepEqual(moved, ['meter:build', 'overview', 'keyboard-shortcuts'])
  // The dashboard behind the dialog follows at once.
  const first = await page.locator('[data-testid^="widget-"]').first().getAttribute('data-testid')
  assert.equal(first, 'widget-meter:build')

  // Esc cancels a drag in progress; the dialog stays open.
  const a = await centre(grip('overview'))
  await page.mouse.move(a.x, a.y)
  await page.mouse.down()
  for (let i = 1; i <= 8; i++) await page.mouse.move(a.x, a.y + i * 20)
  await page.keyboard.press('Escape')
  await page.mouse.up()
  assert.deepEqual(await order(section), moved)
  assert.ok(await dialog.isVisible(), 'Esc during a drag closed the settings')

  // Touch (real touch events through CDP): move Shortcuts to the top.
  const cdp = await context.newCDPSession(page)
  await cdp.send('Emulation.setTouchEmulationEnabled', { enabled: true, maxTouchPoints: 1 })
  const s = await centre(grip('keyboard-shortcuts'))
  const top = await centre(section.locator('[data-widget="meter:build"]'))
  const touch = (type, y) => cdp.send('Input.dispatchTouchEvent', { type, touchPoints: type === 'touchEnd' ? [] : [{ x: s.x, y }] })
  await touch('touchStart', s.y)
  for (let i = 1; i <= 20; i++) await touch('touchMove', s.y + ((top.y - 10 - s.y) * i) / 20)
  await touch('touchEnd')
  await cdp.send('Emulation.setTouchEmulationEnabled', { enabled: false })
  const touched = await order(section)
  assert.equal(touched[0], 'keyboard-shortcuts', 'touch drag: ' + touched.join(','))

  // Keyboard on the grip still works.
  await grip('meter:build').focus()
  await page.keyboard.press('Alt+ArrowDown')
  assert.equal((await order(section)).indexOf('meter:build'), 2)
  assert.match(await section.getByTestId('order-status').textContent(), /position 3/)

  // Every move above was saved at once: closing and reopening keeps the order.
  const kept = await order(section)
  await closeSettings(page)
  dialog = await openSettings(page, 'dashboard')
  await page.getByTestId('settings-dashboard').locator('[data-widget]').first().waitFor()
  assert.deepEqual(await order(page.getByTestId('settings-dashboard')), kept)

  // Drag again, close, reload: the order is kept.
  const s2 = page.getByTestId('settings-dashboard')
  await s2.scrollIntoViewIfNeeded()
  const g = await centre(s2.locator('[data-widget="overview"] [data-testid="drag-handle"]'))
  // The order from above was kept, so drop it on whatever row is first now.
  const t = await centre(s2.locator('[data-widget]').first())
  await page.mouse.move(g.x, g.y)
  await page.mouse.down()
  for (let i = 1; i <= 15; i++) await page.mouse.move(g.x, g.y + ((t.y - 8 - g.y) * i) / 15)
  await page.mouse.up()
  assert.equal((await order(s2))[0], 'overview')
  await closeSettings(page)
  await page.reload()
  await page.getByTestId('dashboard').waitFor({ timeout: 15000 })
  assert.equal(await page.locator('[data-testid^="widget-"]').first().getAttribute('data-testid'), 'widget-overview')
  dialog = await openSettings(page, 'dashboard')
  await page.getByTestId('settings-dashboard').locator('[data-widget]').first().waitFor()
  assert.equal((await order(page.getByTestId('settings-dashboard')))[0], 'overview')

  // Dark theme and a phone, mid-drag.
  await page.evaluate(() => {
    document.documentElement.dataset.theme = 'dark'
    document.documentElement.dataset.palette = 'dark'
  })
  const s3 = page.getByTestId('settings-dashboard')
  await s3.scrollIntoViewIfNeeded()
  const d = await centre(s3.locator('[data-widget="overview"] [data-testid="drag-handle"]'))
  await page.mouse.move(d.x, d.y)
  await page.mouse.down()
  for (let i = 1; i <= 6; i++) await page.mouse.move(d.x, d.y + i * 12)
  await page.waitForTimeout(250) // let the other rows finish moving
  const darkShot = await shot(page, 'dashboard-drag-desktop-dark')
  await page.keyboard.press('Escape')
  await page.mouse.up()
  await closeSettings(page)
  assert.deepEqual(errors, [])
  console.log('screenshots', midDrag, darkShot)
  await context.close()
})

test('settings on a phone: drag by touch, auto-scroll near the edge', async () => {
  // Keep the shorter widget list scrollable for the edge-drag check.
  const { context, page, errors } = await withMeters({ width: 390, height: 480 }, [
    { kind: 'meter', id: 'storage', title: 'Storage' },
    { kind: 'meter', id: 'network', title: 'Network' },
  ])
  await page.getByTestId('dashboard').waitFor({ timeout: 15000 })
  const settings = await openSettings(page)
  await settings.getByTestId('settings-tab-connection').click()
  await settings.getByTestId('settings-connection').waitFor()
  await settings.getByTestId('settings-tab-dashboard').click()
  const section = page.getByTestId('settings-dashboard')
  await section.locator('[data-widget]').first().waitFor()
  const grip = section.locator('[data-widget="keyboard-shortcuts"] [data-testid="drag-handle"]')
  await grip.scrollIntoViewIfNeeded()
  const pane = settings.getByRole('tabpanel')
  const before = await pane.evaluate((p) => {
    p.scrollTop = p.scrollHeight
    return p.scrollTop
  })
  assert.ok(before > 0, 'the dashboard group must be scrollable in this viewport')
  const box = await pane.evaluate((p) => {
    const r = p.getBoundingClientRect()
    return { top: r.top, bottom: r.bottom }
  })
  const cdp = await context.newCDPSession(page)
  await cdp.send('Emulation.setTouchEmulationEnabled', { enabled: true, maxTouchPoints: 1 })
  const s = await centre(grip)
  const touch = (type, y) => cdp.send('Input.dispatchTouchEvent', { type, touchPoints: type === 'touchEnd' ? [] : [{ x: s.x, y }] })
  await touch('touchStart', s.y)
  for (let i = 1; i <= 10; i++) await touch('touchMove', s.y + ((box.top + 10 - s.y) * i) / 10)
  // Hold near the top edge: the pane scrolls up by itself.
  for (let i = 0; i < 30; i++) {
    await touch('touchMove', box.top + 10 + (i % 2))
    await page.waitForTimeout(16)
  }
  const during = await pane.evaluate((p) => p?.scrollTop ?? 0)
  assert.ok(during < before, `pane did not auto-scroll (${before} → ${during})`)
  await page.waitForTimeout(250) // let the other rows finish moving
  const phoneShot = await shot(page, 'dashboard-drag-phone-light')
  await page.evaluate(() => {
    document.documentElement.dataset.theme = 'dark'
    document.documentElement.dataset.palette = 'dark'
  })
  await page.waitForTimeout(100)
  const phoneDark = await shot(page, 'dashboard-drag-phone-dark')
  await touch('touchEnd')
  const ids = await order(section)
  assert.ok(ids.indexOf('keyboard-shortcuts') < ids.length - 1, 'touch drag on a phone: ' + ids.join(','))
  const overflow = await page.getByTestId('settings').evaluate((el) => el.scrollWidth - el.clientWidth)
  assert.ok(overflow <= 0, 'settings overflow sideways')
  await closeSettings(page)
  assert.deepEqual(errors, [])
  console.log('screenshots', phoneShot, phoneDark)
  await context.close()
})
