// Phone navigation against sandbox mogud (fake Pi): the header names the
// connected daemon and starts a new session without the drawer, keeping the
// project's draft; drawer rows and their actions are touch-sized and shown
// without hover; long names never overflow at 320 or 390 px; and a session of
// another daemon is named for its own machine, not the workspace's.
import { test, after } from 'node:test'
import assert from 'node:assert/strict'
import { env, launch, open, pairForm, send, serve, shot, startDaemon } from './helpers.mjs'

const browser = await launch()
const server = await serve()
after(async () => {
  await browser.close()
  await server.close()
})

const input = (page) => page.getByTestId('composer-input')
const userMessage = (page, text) => page.locator('[data-role="user"]', { hasText: text })
const TOUCH = 40

async function until(fn, ms, what) {
  const end = Date.now() + ms
  while (Date.now() < end) {
    if (await fn()) return
    await new Promise((r) => setTimeout(r, 100))
  }
  throw new Error('timed out waiting for ' + what)
}

/** project sets up the daemon's project from the drawer, then closes it. */
async function project(page, name) {
  await openDrawer(page)
  await page.waitForFunction(() => document.querySelector('[data-testid="project-setup"],[data-testid="project-button"]'))
  if (await page.getByTestId('project-setup').isVisible()) {
    await page.getByTestId('project-setup').click()
    await page.getByTestId('project-form').waitFor()
    if (name) await page.getByTestId('project-name').fill(name)
    await page.getByTestId('project-save').click()
    await page.getByTestId('project-form').waitFor({ state: 'detached' })
  }
  await page.getByTestId('project-button').waitFor()
  await closeDrawer(page)
}

/** activeFile is the file of the viewed session's Active row (rendered while the drawer is closed). */
async function activeFile(page) {
  const entry = page.locator('[data-testid="active-entry"][data-active="true"]')
  await entry.waitFor({ state: 'attached', timeout: 15000 })
  await until(async () => ((await entry.getAttribute('title')) ?? '').endsWith('.jsonl'), 15000, 'the session file')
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
async function headerFits(page, width) {
  const r = await page.getByTestId('main-header').evaluate((h) => ({
    overflow: h.scrollWidth - h.clientWidth,
    right: Math.max(...[...h.querySelectorAll('button,h1')].map((e) => e.getBoundingClientRect().right)),
    nameClipped: (() => {
      const n = h.querySelector('[data-testid="connection-name"]')
      return n ? n.scrollWidth > n.clientWidth : null
    })(),
    title: h.querySelector('[data-testid="tab-title"]')?.clientWidth ?? 0,
  }))
  assert.ok(r.overflow <= 0 && r.right <= width, `header overflows at ${width}px: ` + JSON.stringify(r))
  return r
}

async function openDrawer(page) {
  if (await page.getByTestId('show-sidebar').isVisible()) await page.getByTestId('show-sidebar').click()
  await page.getByTestId('new-session').waitFor()
  await page.waitForTimeout(300)
}

async function closeDrawer(page) {
  if (await page.getByTestId('hide-sidebar').isVisible()) await page.keyboard.press('Escape')
  await page.waitForTimeout(300)
}

test('phone header: daemon name, new session keeps the draft, touch-sized drawer', async () => {
  const shots = []
  const { context, page, errors } = await open(browser, server.base, { width: 390, height: 844 })
  await project(page)
  await page.getByTestId('home').waitFor()

  // The header names the daemon beside its dot and offers a new session.
  await until(async () => (await page.getByTestId('connection-name').innerText()).trim() === 'localhost', 10000, 'daemon name')
  assert.equal(await page.getByTestId('connection-status').getAttribute('data-elsewhere'), null)
  for (const id of ['show-sidebar', 'header-new-session', 'header-menu']) await assertTouch(page.getByTestId(id), id)
  assert.ok((await box(page.getByTestId('connection-status'))).height >= TOUCH)
  await headerFits(page, 390)

  // A session, then New session from the header: the composer is the project's draft.
  await send(page, 'PHONE_FIRST')
  await page.getByText('Fixture prompt completed').last().waitFor({ timeout: 15000 })
  const file = await activeFile(page)
  assert.equal(await page.getByTestId('header-new-session').getAttribute('aria-current'), null)
  await page.getByTestId('header-new-session').click()
  await page.getByTestId('home').waitFor({ timeout: 5000 })
  assert.equal(await page.getByTestId('header-new-session').getAttribute('aria-current'), 'page')
  await input(page).fill('PHONE_DRAFT')

  // Back to the session from the drawer, and to the draft again from the header.
  await openDrawer(page)
  const entry = page.locator(`[data-testid="active-entry"][title="${file}"]`)
  await entry.first().waitFor({ timeout: 10000 })
  shots.push(await shot(page, 'mobile-nav-drawer'))

  // Drawer controls are touch-sized and visible without hover.
  for (const id of ['new-session', 'open-resume', 'project-button', 'active-close', 'history-more', 'recent-fold', 'open-settings']) {
    const el = page.getByTestId(id).first()
    if (!(await el.count())) continue
    const b = await box(el)
    assert.ok(b.height >= TOUCH, `${id} is ${b.height}px tall`)
    if (id !== 'new-session' && id !== 'project-button' && id !== 'recent-fold') assert.ok(b.width >= TOUCH, `${id} is ${b.width}px wide`)
    assert.ok(await el.isVisible(), id + ' hidden')
  }
  for (const id of ['active-actions', 'row-actions']) {
    const el = page.getByTestId(id).first()
    if (await el.count()) assert.equal(await el.evaluate((e) => getComputedStyle(e).opacity), '1', id + ' needs hover')
  }
  for (const id of ['active-entry', 'session-entry']) {
    const el = page.getByTestId(id).first()
    if (await el.count()) assert.ok((await box(el)).height >= 44, id + ' shorter than 44px')
  }

  await entry.first().click()
  await userMessage(page, 'PHONE_FIRST').waitFor({ timeout: 10000 })
  assert.equal(await page.getByTestId('show-sidebar').isVisible(), true, 'the drawer closes after picking')
  await page.getByTestId('header-new-session').click()
  await until(async () => (await input(page).inputValue()) === 'PHONE_DRAFT', 5000, 'the kept draft')
  shots.push(await shot(page, 'mobile-nav-header-390'))

  // Project list rows are touch-sized too.
  await openDrawer(page)
  await page.getByTestId('project-button').click()
  await page.getByTestId('project-list').waitFor()
  assert.ok((await box(page.getByTestId('project-row').first())).height >= 44, 'project row')
  await assertTouch(page.getByTestId('project-more').first(), 'project-more')
  assert.ok((await box(page.getByTestId('project-add'))).height >= 44, 'project add')
  await page.keyboard.press('Escape')
  await closeDrawer(page)

  // 320 px, long names (English and CJK) and a running state: still no overflow.
  await page.setViewportSize({ width: 320, height: 640 })
  await page.waitForTimeout(200)
  for (const long of ['very-long-daemon-host-name.example.internal', '非常长的守护进程机器名称用于测试截断效果']) {
    await page.evaluate((text) => {
      document.querySelector('[data-testid="connection-name"]').textContent = text
      document.querySelector('[data-testid="tab-title"]').textContent = text + ' ' + text
    }, long)
    const r = await headerFits(page, 320)
    assert.equal(r.nameClipped, true, 'a long daemon name is not truncated')
    assert.ok(r.title >= 24, 'the title lost all its room: ' + JSON.stringify(r))
  }
  shots.push(await shot(page, 'mobile-nav-header-320'))
  await openDrawer(page)
  const drawer = await page.getByTestId('sidebar-list').evaluate((l) => l.scrollWidth - l.clientWidth)
  assert.ok(drawer <= 0, 'the drawer list scrolls sideways')
  shots.push(await shot(page, 'mobile-nav-drawer-320'))
  await closeDrawer(page)

  // Desktop keeps its header: no phone-only controls, a 28px dot button.
  await page.setViewportSize({ width: 1280, height: 800 })
  await page.waitForTimeout(200)
  assert.equal(await page.getByTestId('header-new-session').count(), 0)
  assert.equal(await page.getByTestId('connection-name').count(), 0)
  const dot = await box(page.getByTestId('connection-status'))
  assert.ok(dot.width === 28 && dot.height === 28, 'desktop connection button ' + JSON.stringify(dot))

  assert.deepEqual(errors, [])
  console.log('screenshots', shots.join(' '))
  await context.close()
})

test('phone header names the machine of a session viewed from another daemon', async () => {
  const b = await startDaemon('mobile-b')
  try {
    const { context, page, errors } = await open(browser, server.base, { width: 390, height: 844 }, { daemons: [b.url] })
    await project(page)
    await send(page, 'ON_MACHINE_A')
    await page.getByText('Fixture prompt completed').last().waitFor({ timeout: 15000 })
    const fileA = await activeFile(page)

    // Add daemon B from the header's daemon button.
    await page.getByTestId('connection-status').click()
    await page.getByTestId('daemon-panel').waitFor({ timeout: 5000 })
    await page.getByTestId('daemon-add').click()
    await page.getByTestId('connect-url').fill(b.url)
    await pairForm(page, b)
    const nameB = 'localhost:' + new URL(b.url).port
    await until(async () => (await page.getByTestId('connection-name').innerText()).trim() === nameB, 15000, 'daemon B in the header')
    await closeDrawer(page)
    await project(page, 'Beta')
    await input(page).waitFor({ timeout: 10000 })

    // View A's session from Active while B stays the workspace.
    await openDrawer(page)
    await page.locator(`[data-testid="active-entry"][title="${fileA}"]`).click()
    await userMessage(page, 'ON_MACHINE_A').waitFor({ timeout: 15000 })
    await closeDrawer(page)
    // Both daemons are "localhost" here: the port tells them apart.
    const nameA = 'localhost:' + new URL(env.url).port
    let shown = ''
    await until(async () => (shown = (await page.getByTestId('connection-name').innerText()).trim()) === nameA, 10000, 'daemon A in the header, not ' + JSON.stringify(shown))
    const status = page.getByTestId('connection-status')
    assert.equal(await status.getAttribute('data-elsewhere'), 'true')
    assert.ok(await page.getByTestId('connection-elsewhere').isVisible())
    assert.match(await status.getAttribute('aria-label'), new RegExp(nameA + '.*workspace on ' + nameB))
    await headerFits(page, 390)
    const elsewhere = await shot(page, 'mobile-nav-elsewhere')

    // Back to B's work: the marker goes.
    await page.getByTestId('header-new-session').click()
    await until(async () => (await page.getByTestId('connection-name').innerText()).trim() === nameB, 15000, 'back to B')
    assert.equal(await status.getAttribute('data-elsewhere'), null)
    assert.deepEqual(errors, [])
    console.log('screenshot', elsewhere)
    await context.close()
  } finally {
    await b.stop()
  }
})
