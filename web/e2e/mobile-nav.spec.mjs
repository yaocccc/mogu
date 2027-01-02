// Phone navigation against sandbox mogud (fake Pi): actions-only menu,
// a shared New session draft, touch-sized drawer, and the active daemon's identity
// in the accessible header description when viewing a different machine.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { hostname } from 'node:os'
import { browserFixture, env, holdRow, pairDevice, pairForm, send, setupProject, shot, startDaemon, waitBeforeDeadline, waitForOpenDrawer } from './helpers.mjs'

const site = browserFixture()

const input = (page) => page.getByTestId('composer-input')
const userMessage = (page, text) => page.locator('[data-role="user"]', { hasText: text })
const TOUCH = 40

/** project sets up the daemon's project from the drawer, then closes it. */
async function project(page, name) {
  await openDrawer(page)
  await setupProject(page, name)
  await closeDrawer(page)
}

/** activeFile is the file of the viewed session's Active row (rendered while the drawer is closed). */
async function activeFile(page) {
  const entry = page.locator('[data-testid="active-entry"][data-active="true"]')
  await entry.waitFor({ state: 'attached', timeout: 15000 })
  await waitBeforeDeadline(async () => ((await entry.getAttribute('title')) ?? '').endsWith('.jsonl'), 15000, 'the session file')
  return entry.getAttribute('title')
}

async function box(locator) {
  const b = await locator.boundingBox()
  assert.ok(b, 'not laid out')
  return b
}

async function assertTouch(locator, what) {
  const b = await box(locator)
  assert.ok(b.height >= TOUCH && b.width >= TOUCH, `${what} is ${b.width}x${b.height}, under ${TOUCH}px`)
}

/** The header fits the viewport and nothing in it spills out of its box. */
async function headerFits(page, width, { draft = false } = {}) {
  const r = await page.getByTestId('main-header').evaluate((h) => ({
    overflow: h.scrollWidth - h.clientWidth,
    right: Math.max(...[...h.querySelectorAll('button,h1')].map((e) => e.getBoundingClientRect().right)),
    floating: getComputedStyle(h).position === 'absolute',
    title: h.querySelector('h1') !== null,
  }))
  assert.ok(r.overflow <= 0 && r.right <= width, `header overflows at ${width}px: ` + JSON.stringify(r))
  assert.ok(r.floating && r.title, 'the title floats over the conversation')
  const trigger = page.getByTestId('header-menu')
  const toggle = await box(page.getByTestId('show-sidebar'))
  for (const control of [page.getByTestId('show-sidebar'), trigger]) {
    assert.equal(await control.evaluate(el => getComputedStyle(el).backgroundColor), 'rgba(0, 0, 0, 0)')
  }
  const name = await box(trigger.getByTestId('tab-title'))
  const arrow = await box(trigger.locator('svg'))
  const label = trigger.getByTestId('header-project')
  if (draft) {
    assert.equal(await label.count(), 0, 'the centered picker already names the project')
  } else {
    const project = await box(label)
    assert.ok(project.width > 20 && project.x >= name.x + name.width - 1 && project.x + project.width <= arrow.x + 1)
  }
  assert.ok(name.x >= toggle.x + toggle.width && name.x + name.width <= arrow.x + 1)
  assert.equal(await page.getByTestId('header-new-session').count(), 0)
  assert.equal(await page.getByTestId('header-cwd').count(), 0)
  assert.equal(await page.getByTestId('header-branch').count(), 0)
}

async function startNew(page) {
  await more(page)
  await page.getByTestId('header-menu-new').click()
}

async function more(page) {
  await page.getByTestId('header-menu').click()
  await page.getByTestId('header-menu-daemon').waitFor({ timeout: 5000 })
  const menu = page.getByRole('menu')
  assert.ok(await menu.evaluate(el => [...el.children].every(child => child.matches('button[role="menuitem"]'))))
  assert.equal(await menu.locator('h1, [data-testid="header-cwd"], [data-testid="connection-name"]').count(), 0)
}

async function openDrawer(page) {
  if (await page.getByTestId('show-sidebar').isVisible()) await page.getByTestId('show-sidebar').click()
  await page.getByTestId('new-session').waitFor()
  await waitForOpenDrawer(page)
}

async function closeDrawer(page) {
  if (await page.getByTestId('hide-sidebar').isVisible()) await page.keyboard.press('Escape')
  await page.getByTestId('sidebar').waitFor({ state: 'hidden', timeout: 2000 })
}

test('phone draft switches projects in a centered dialog without opening the drawer', async t => {
  const daemon = await startDaemon('mobile-picker')
  t.after(() => daemon.stop())
  const { credential, deviceId } = await pairDevice('e2e', daemon)
  const { context, page, errors } = await site.open(
    { width: 320, height: 640 },
    { hasTouch: true, paired: { url: daemon.url, credential, deviceId }, daemons: [daemon.url] },
  )
  t.after(() => context.close())
  await project(page, 'Orchid')
  await input(page).fill('unsent')
  const trigger = page.getByTestId('draft-project')
  await trigger.tap()
  const picker = page.getByRole('dialog', { name: 'Choose project' })
  await picker.waitFor({ timeout: 5000 })
  const rect = await box(picker)
  assert.ok(Math.abs(rect.y + rect.height / 2 - 320) < 2)
  assert.equal(await page.locator('aside[aria-hidden]').getAttribute('aria-hidden'), 'true')
  assert.equal(await page.getByTestId('project-list').count(), 0)
  await picker.getByText('Add project…').tap()
  await page.getByTestId('project-path').fill('~/')
  await page.getByTestId('project-name').fill('Iris')
  await page.getByTestId('project-save').tap()
  await page.getByTestId('project-form').waitFor({ state: 'detached' })
  await trigger.filter({ hasText: 'Iris' }).waitFor()
  assert.equal(await input(page).inputValue(), 'unsent')
  await input(page).fill('edited on Iris')
  await trigger.tap()
  await picker.getByRole('button', { name: /Orchid/ }).waitFor()
  await shot(page, 'mobile-draft-picker')
  await picker.getByRole('button', { name: /Orchid/ }).tap()
  await picker.waitFor({ state: 'detached' })
  assert.equal(await input(page).inputValue(), 'edited on Iris')
  assert.equal(await input(page).evaluate(el => el === document.activeElement), true)
  assert.equal(await page.getByTestId('active-entry').count(), 0)
  await openDrawer(page)
  const dot = page.getByTestId('new-session').getByTestId('draft-dot')
  assert.equal(await dot.isVisible(), true)
  await shot(page, 'mobile-draft-dot')
  await closeDrawer(page)
  await page.getByTestId('send').tap()
  await page.getByTestId('active-entry').first().waitFor({ state: 'attached', timeout: 15000 })
  await openDrawer(page)
  assert.equal(await dot.count(), 0)
  assert.deepEqual(errors, [])
})

test('phone header: title menu, new session keeps the draft, touch-sized drawer', async t => {
  const shots = []
  const { context, page, errors } = await site.open({ width: 390, height: 844 })
  t.after(() => context.close())
  await project(page, 'Orchid')
  await page.getByTestId('empty-session').waitFor()
  const label = page.getByTestId('draft-project')
  assert.equal(await label.isVisible(), true)
  assert.equal((await label.innerText()).trim(), 'Orchid')

  await headerFits(page, 390, { draft: true })
  await more(page)
  assert.ok((await page.getByTestId('main-header').getAttribute('aria-description')).startsWith(`Connected to ${hostname()} (`))
  for (const id of ['show-sidebar', 'header-menu', 'header-menu-new']) await assertTouch(page.getByTestId(id), id)
  await page.keyboard.press('Escape')

  // A session, then New session from the header: the composer is the daemon's draft.
  assert.ok(await input(page).isEditable())
  await send(page, 'PHONE_FIRST')
  await page.getByText('Fixture prompt completed').last().waitFor({ timeout: 15000 })
  const file = await activeFile(page)
  const ctx = page.getByTestId('header-ctx')
  await ctx.waitFor({ timeout: 5000 })
  await headerFits(page, 390)
  assert.equal(await page.getByTestId('header-project').innerText(), 'Orchid')
  assert.match(await ctx.innerText(), /^\d+(?:\.\d+)?%$/)
  await ctx.click()
  assert.equal(await page.getByRole('dialog').count(), 0)
  await startNew(page)
  await page.getByTestId('empty-session').waitFor({ timeout: 5000 })
  await waitBeforeDeadline(() => input(page).evaluate(el => el === document.activeElement), 5000, 'explicit New focuses the composer')
  assert.equal(await page.getByTestId('tab-title').innerText(), 'New session')
  assert.equal((await label.innerText()).trim(), 'Orchid')
  await input(page).fill('PHONE_DRAFT')

  // Back to the session from the drawer, and to the draft again from the header.
  await openDrawer(page)
  const entry = page.locator(`[data-testid="active-entry"][title="${file}"]`)
  await entry.first().waitFor({ timeout: 10000 })
  const search = page.getByTestId('open-resume')
  const create = page.getByTestId('new-session')
  const searchIcon = await box(search.locator('svg'))
  const createIcon = await box(create.locator('svg'))
  assert.equal(createIcon.width, 20)
  assert.equal(searchIcon.width, 20)
  const createBox = await box(create)
  assert.ok(createBox.height >= 44)
  assert.ok(createBox.y >= searchIcon.y + searchIcon.height)
  assert.equal(await create.getAttribute('aria-current'), 'page')
  assert.equal(await page.getByTestId('open-home').count(), 0)
  assert.ok(createBox.width >= (await box(page.getByTestId('sidebar'))).width - 16)
  assert.notEqual(await create.evaluate(el => getComputedStyle(el).backgroundColor), 'rgba(0, 0, 0, 0)')
  for (const id of ['header-ctx', 'header-menu']) assert.equal(await page.getByTestId(id).isVisible(), false)
  shots.push(await shot(page, 'mobile-nav-drawer'))

  // PHONE_FIRST has a single saved row with a long-press menu.
  async function drawerControl(id) {
    const controls = page.getByTestId(id)
    assert.ok(await controls.count() > 0, id + ' missing from drawer')
    return controls.first()
  }

  // Drawer controls are touch-sized and visible without hover.
  for (const id of ['new-session', 'open-resume', 'project-button', 'recent-fold', 'open-settings']) {
    const el = await drawerControl(id)
    const b = await box(el)
    assert.ok(b.height >= TOUCH, `${id} is ${b.height}px tall`)
    if (id !== 'project-button' && id !== 'recent-fold') assert.ok(b.width >= TOUCH, `${id} is ${b.width}px wide`)
    assert.ok(await el.isVisible(), id + ' hidden')
  }
  // The full row remains the touch target, without a separate close control.
  assert.equal(await page.getByTestId('active-close').count(), 0)
  assert.equal((await box(entry)).height, 40, 'session row should match the drawer controls')
  assert.equal(await page.getByTestId('active-row').filter({ has: entry }).getByTestId('history-more').count(), 1)
  assert.equal(await page.locator(`[data-testid="session-entry"][title="${file}"]`).count(), 0)

  await entry.first().click()
  await userMessage(page, 'PHONE_FIRST').waitFor({ timeout: 10000 })
  assert.equal(await page.getByTestId('show-sidebar').isVisible(), true, 'the drawer closes after picking')

  // Grouping controls and project list rows are touch-sized too.
  await openDrawer(page)
  await page.getByTestId('project-button').click()
  const groups = page.getByTestId('group-menu')
  await groups.waitFor()
  assert.equal(await page.getByTestId('project-list').count(), 0)
  for (const id of ['group-status', 'group-project']) {
    assert.ok((await box(groups.getByTestId(id))).height >= TOUCH, id)
  }
  await groups.getByTestId('group-status').click()
  await groups.waitFor({ state: 'hidden' })
  await closeDrawer(page)
  await send(page, '/project')
  await page.getByTestId('project-list').waitFor()
  assert.equal(await groups.count(), 0)
  assert.ok((await box(page.getByTestId('project-row').first())).height >= 44, 'project row')
  assert.equal(await page.getByTestId('project-more').first().evaluate(e => getComputedStyle(e).opacity), '0')
  await holdRow(page, page.getByTestId('project-row').first())
  await page.getByTestId('menu-pin').waitFor({ timeout: 3000 })
  await page.keyboard.press('Escape')
  assert.ok((await box(page.getByTestId('project-add'))).height >= 44, 'project add')
  await page.keyboard.press('Escape')
  await closeDrawer(page)

  await startNew(page)
  await waitBeforeDeadline(async () => (await input(page).inputValue()) === 'PHONE_DRAFT', 5000, 'the kept draft')
  shots.push(await shot(page, 'mobile-nav-header-390'))

  // At 320px both the title and the menu fit.
  await page.setViewportSize({ width: 320, height: 640 })
  await page.waitForTimeout(200)
  await headerFits(page, 320, { draft: true })
  await more(page)
  const menu = await box(page.getByRole('menu'))
  assert.ok(menu.x >= 0 && menu.x + menu.width <= 320)
  shots.push(await shot(page, 'mobile-nav-header-320'))
  await page.keyboard.press('Escape')
  await openDrawer(page)
  const drawer = await page.getByTestId('sidebar-list').evaluate((l) => l.scrollWidth - l.clientWidth)
  assert.ok(drawer <= 0, 'the drawer list scrolls sideways')
  shots.push(await shot(page, 'mobile-nav-drawer-320'))
  await closeDrawer(page)

  // The desktop title still opens session actions without a status dot.
  await page.setViewportSize({ width: 1280, height: 800 })
  await page.waitForTimeout(200)
  assert.equal(await page.getByTestId('header-new-session').count(), 0)
  assert.equal(await page.getByTestId('connection-name').count(), 0)
  assert.equal(await page.getByTestId('connection-status').count(), 0)
  await page.getByTestId('header-menu').click()
  await page.getByTestId('header-menu-daemon').click()
  await page.getByTestId('daemon-panel').waitFor({ timeout: 5000 })

  assert.deepEqual(errors, [])
  console.log('screenshots', shots.join(' '))
})

test('phone drawer follows a pull from the middle and leaves the edges to the system', async t => {
  const width = 390
  const { context, page, errors } = await site.open({ width, height: 844 }, { hasTouch: true, isMobile: true })
  t.after(() => context.close())
  await input(page).waitFor()
  const cdp = await context.newCDPSession(page)
  // Drop the fixture's initial about:blank so Chromium's edge-back gesture can't leave the app.
  await cdp.send('Page.resetNavigationHistory')
  const point = (x, y = 420) => ({ x, y })
  const touch = (type, ...touchPoints) => cdp.send('Input.dispatchTouchEvent', { type, touchPoints })
  const drawer = page.locator('aside[aria-hidden]')
  const settled = async open => {
    await drawer.waitFor({ state: open ? 'visible' : 'hidden', timeout: 2000 })
    assert.equal(await drawer.getAttribute('aria-hidden'), String(!open))
    if (open) await waitBeforeDeadline(async () => {
      const b = await box(drawer)
      return Math.abs(b.x) < 1
    }, 1500, 'drawer at rest')
  }

  const middle = width / 2
  // System back, wrong direction, and vertical scrolling must not open the drawer.
  for (const [start, move] of [[point(12), point(160)], [point(middle), point(90)], [point(middle), point(middle + 2, 360)]]) {
    await touch('touchStart', start)
    await touch('touchMove', move)
    await touch('touchMove', point(260, 340))
    await touch('touchEnd')
    await settled(false)
  }
  // A finger can move several pixels before Chromium emits its first touchmove.
  // Check the actual drawer position while it is still below that threshold.
  await touch('touchStart', point(middle))
  for (const dx of [1, 3, 5, 8]) await touch('touchMove', point(middle + dx, 421))
  await waitBeforeDeadline(async () => {
    const r = await box(drawer)
    return r && Math.abs(r.x + r.width - 8) < 1
  }, 1500, 'drawer follows the first 8px')
  await touch('touchCancel')
  await settled(false)

  // A slightly diagonal start should not discard the entire horizontal pull.
  await touch('touchStart', point(middle))
  for (const [dx, dy] of [[1, 3], [4, 6], [10, 9], [12, 12], [24, 13], [60, 14]]) {
    await touch('touchMove', point(middle + dx, 420 + dy))
  }
  await touch('touchEnd')
  await settled(true)
  await page.touchscreen.tap(360, 420)
  await settled(false)

  // Below the native drag threshold a wobbly button tap must still click.
  const trigger = await box(page.getByTestId('show-sidebar'))
  const tap = { x: trigger.x + trigger.width / 2, y: trigger.y + trigger.height / 2 }
  await touch('touchStart', tap)
  await touch('touchMove', { ...tap, x: tap.x + 7 })
  await touch('touchEnd')
  await settled(true)
  await page.touchscreen.tap(360, 420)
  await settled(false)

  // A code block in the middle must still pan natively in either direction.
  const code = await page.evaluateHandle(() => {
    const sample = document.createElement('div')
    sample.className = 'md'
    sample.style.cssText = 'position:absolute;inset:40% 0 auto;z-index:1'
    const pre = sample.appendChild(document.createElement('pre'))
    pre.appendChild(document.createElement('code')).textContent = 'x'.repeat(300)
    document.querySelector('main').appendChild(sample)
    pre.scrollLeft = 500
    return pre
  })
  const codeBox = await box(code)
  const y = codeBox.y + codeBox.height / 2
  assert.ok(await code.evaluate((el, p) => el.scrollLeft === 500 && el.contains(document.elementFromPoint(p.x, p.y)), point(middle, y)))
  await touch('touchStart', point(middle, y))
  await touch('touchMove', point(middle + 75, y))
  await touch('touchMove', point(middle + 155, y))
  await touch('touchEnd')
  await settled(false)
  await waitBeforeDeadline(() => code.evaluate(el => Math.abs(el.scrollLeft - 500) > 20), 1500, 'code scrolled')
  await code.evaluate(el => el.parentElement.remove())

  // Timed gestures: CDP timestamps set event.timeStamp, so speed never depends on load.
  const swipe = async (from, steps, after = 0) => {
    let t = Date.now() / 1000
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [point(from)], timestamp: t })
    for (const [x, ms] of steps) {
      t += ms / 1000
      await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [point(x)], timestamp: t })
    }
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [], timestamp: t + after / 1000 })
  }
  // A quick 30px flick opens and closes; the same distance dragged slowly snaps back.
  await swipe(middle, [[middle + 12, 16], [middle + 30, 16]], 16)
  await settled(true)
  await swipe(middle, [[middle - 12, 16], [middle - 30, 16]], 16)
  await settled(false)
  await swipe(middle, [[middle + 10, 80], [middle + 20, 200], [middle + 30, 200]], 200)
  await settled(false)
  // A slow pull of about 50px is enough either way.
  await swipe(middle, [[middle + 10, 80], [middle + 30, 200], [middle + 52, 200]], 200)
  await settled(true)
  await swipe(middle, [[middle - 10, 80], [middle - 30, 200], [middle - 52, 200]], 200)
  await settled(false)
  // A sluggish first move is no pull; dragging back to the start or flicking back cancels.
  await swipe(middle, [[middle + 40, 500]], 50)
  await settled(false)
  await swipe(middle, [[middle + 10, 50], [middle + 100, 150], [middle + 4, 300]], 200)
  await settled(false)
  await swipe(middle, [[middle + 10, 50], [middle + 90, 300], [middle + 60, 40]], 10)
  await settled(false)

  // Dismissing the phone keyboard can leave the composer focused. Only a committed open should blur it.
  await input(page).focus()
  for (const [distance, end] of [[20, 'touchEnd'], [140, 'touchCancel'], [140, 'touchEnd']]) {
    await touch('touchStart', point(middle))
    await touch('touchMove', point(middle + distance))
    await drawer.waitFor({ state: 'visible', timeout: 2000 })
    const rect = await box(drawer)
    const visible = rect.x + rect.width
    assert.ok(Math.abs(visible - distance) < 2, `pull ${distance}, exposed ${visible}`)
    const opacity = await drawer.evaluate(el => Number(getComputedStyle(el.previousElementSibling).opacity))
    assert.ok(Math.abs(opacity - visible / rect.width) < 0.01, 'scrim follows the finger')
    await touch(end)
    const opened = distance > 100 && end === 'touchEnd'
    await settled(opened)
    assert.equal(await input(page).evaluate(el => el === document.activeElement), !opened, `composer focus after ${distance}px ${end}`)
  }
  const corners = el => {
    const s = getComputedStyle(el)
    return [s.borderTopLeftRadius, s.borderTopRightRadius, s.borderBottomLeftRadius, s.borderBottomRightRadius]
  }
  assert.deepEqual(await drawer.evaluate(corners), ['0px', '16px', '0px', '16px'])
  await touch('touchStart', point(middle))
  await touch('touchMove', point(55))
  await touch('touchEnd')
  await settled(false)
  await page.getByTestId('show-sidebar').tap()
  await settled(true)
  await page.touchscreen.tap(360, 420)
  await settled(false)

  // Crossing the desktop breakpoint during a gesture discards the pull.
  await touch('touchStart', point(middle))
  await touch('touchMove', point(middle + 130))
  await drawer.waitFor({ state: 'visible', timeout: 2000 })
  await page.setViewportSize({ width: 1024, height: 844 })
  await page.getByTestId('hide-sidebar').waitFor({ timeout: 3000 })
  await touch('touchEnd')
  assert.deepEqual(await page.locator('aside').first().evaluate(corners), Array(4).fill('0px'))
  await page.setViewportSize({ width, height: 844 })
  await page.getByTestId('show-sidebar').waitFor()
  await settled(false)
  assert.deepEqual(errors, [])
})

test('phone header names the machine of a session viewed from another daemon', async t => {
  const b = await startDaemon('mobile-b')
  t.after(() => b.stop())
  const { context, page, errors } = await site.open({ width: 390, height: 844 }, { daemons: [b.url] })
  t.after(() => context.close())
  await project(page)
  await send(page, 'ON_MACHINE_A')
  await page.getByText('Fixture prompt completed').last().waitFor({ timeout: 15000 })
  const fileA = await activeFile(page)

  // Add daemon B from More.
  await more(page)
  await page.getByTestId('header-menu-daemon').click()
  await page.getByTestId('daemon-panel').waitFor({ timeout: 5000 })
  await page.getByTestId('daemon-add').click()
  await page.getByTestId('connect-url').fill(b.url)
  await pairForm(page, b)
  const nameB = new URL(b.url).host
  const description = () => page.getByTestId('main-header').getAttribute('aria-description')
  assert.ok((await description()).startsWith(`Connected to ${nameB} · mogud `))
  await closeDrawer(page)
  await project(page, 'Beta')
  await page.getByTestId('empty-session').waitFor()
  await input(page).waitFor({ timeout: 10000 })

  // View A's session from Active while B stays the workspace.
  await openDrawer(page)
  await page.locator(`[data-testid="active-entry"][title="${fileA}"]`).click()
  await userMessage(page, 'ON_MACHINE_A').waitFor({ timeout: 15000 })
  await closeDrawer(page)
  // Both daemons report the same hostname, so their socket addresses distinguish them.
  const nameA = new URL(env.url).host
  await headerFits(page, 390)
  // The closed drawer leaves a short visible tag for the other machine.
  await page.getByTestId('header-host').filter({ hasText: nameA }).waitFor({ timeout: 10000 })
  await more(page)
  await waitBeforeDeadline(async () => (await description()).startsWith(`Connected to ${nameA} ·`), 10000, 'daemon A for the viewed session')
  assert.ok((await description()).startsWith(`Connected to ${nameA} · workspace on ${nameB} · mogud `))
  const elsewhere = await shot(page, 'mobile-nav-elsewhere')

  // Back to B's work: the marker goes.
  await page.keyboard.press('Escape')
  await startNew(page)
  await waitBeforeDeadline(async () => (await description()).startsWith(`Connected to ${nameB} · mogud `) && !(await description()).includes(nameA), 15000, 'back to B')
  assert.equal(await page.getByTestId('header-host').count(), 0)
  assert.deepEqual(errors, [])
  console.log('screenshot', elsewhere)
})
