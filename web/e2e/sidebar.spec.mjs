// Sidebar: projects (set up, add with path completion, pin, switch), the one
// RECENTS list (open tabs, drafts and history threads with rename/delete),
// single-line Todo with hover details, the working sweep, plan usage rings,
// two pages choosing projects independently, and the phone drawer.
// Run: scripts/e2e.sh e2e/sidebar.spec.mjs
import { after, before, test } from 'node:test'
import assert from 'node:assert/strict'
import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { connectURL, env, launch, open, send, serve, shot } from './helpers.mjs'

const sandbox = process.env.MOGU_E2E ?? ''
const projDir = join(sandbox, 'proj')
const alphaDir = join(projDir, 'alpha')

let server
let browser

before(async () => {
  assert.ok(sandbox, 'run through scripts/e2e.sh')
  mkdirSync(alphaDir, { recursive: true })
  server = await serve()
  browser = await launch()
})

after(async () => {
  await browser?.close()
  await server?.close()
})

const label = (page) => page.getByTestId('project-name-label')

/** No session file is listed twice (each row's button is titled with its file). */
async function assertListedOnce(page) {
  const files = await page.getByTestId('history').locator(':scope > li > button').evaluateAll((els) => els.map((e) => e.getAttribute('title') ?? '').filter((t) => t.endsWith('.jsonl')))
  assert.equal(new Set(files).size, files.length, 'a session listed twice: ' + files.join(', '))
}

/** textLeft is where the first text of each matching element starts on screen. */
async function textLeft(page, selector) {
  return page.locator(selector).evaluateAll((els) =>
    els.map((el) => {
      const walk = document.createTreeWalker(el, NodeFilter.SHOW_TEXT, { acceptNode: (n) => (n.textContent.trim() ? NodeFilter.FILTER_ACCEPT : NodeFilter.FILTER_SKIP) })
      const node = walk.nextNode()
      if (!node) return NaN
      const r = document.createRange()
      const i = node.textContent.search(/\S/)
      r.setStart(node, i)
      r.setEnd(node, i + 1)
      return r.getBoundingClientRect().left
    }),
  )
}

/** noOverflow checks that nothing in the sidebar runs past its edges. */
async function noOverflow(page, what) {
  const bad = await page.getByTestId('sidebar').evaluate((side) => {
    const box = side.getBoundingClientRect()
    const out = []
    if (side.scrollWidth > side.clientWidth + 1) out.push('sidebar scrolls sideways')
    for (const el of side.querySelectorAll('button, h2, li, footer, span')) {
      const r = el.getBoundingClientRect()
      if (!r.width || !r.height) continue
      if (el.closest('[style*="hidden"], .invisible')) continue
      if (r.left < box.left - 0.5 || r.right > box.right + 0.5) out.push((el.getAttribute('data-testid') || el.tagName) + ' ' + Math.round(r.left) + '–' + Math.round(r.right))
    }
    return out.slice(0, 5)
  })
  assert.deepEqual(bad, [], what + ': overflow')
}

/** clipShot saves a 2× close-up of one element (rings, footer). */
async function clipShot(page, name, testid) {
  if (!env.shots) return ''
  const box = await page.getByTestId(testid).boundingBox()
  const path = join(env.shots, name + '.png')
  await page.screenshot({ path, clip: { x: box.x, y: Math.max(0, box.y - 4), width: box.width, height: box.height + 8 }, scale: 'device' })
  return path
}

/** setSidebarWidth stores a width preference and reloads (before any connection, on a new page). */
function widthInit(width) {
  return (w) => localStorage.setItem('mogu.web.v1:pref:sidebarWidth', JSON.stringify(w))
}

async function until(fn, ms, what) {
  const end = Date.now() + ms
  while (Date.now() < end) {
    if (await fn()) return
    await new Promise((r) => setTimeout(r, 100))
  }
  throw new Error('timed out: ' + what)
}

async function waitLabel(page, name) {
  await page.waitForFunction((n) => document.querySelector('[data-testid="project-name-label"]')?.textContent?.trim() === n, name, { timeout: 10000 })
}

/** chooseProject opens the picker and clicks a project by name. */
async function chooseProject(page, name) {
  await page.getByTestId('project-button').click()
  const row = page.getByTestId('project-row').filter({ hasText: name }).first()
  await row.click()
  await waitLabel(page, name)
}

/** Makes sure "proj" and "alpha" exist, whatever ran before in this sandbox. */
async function ensureProjects(page) {
  await page.getByTestId('sidebar').waitFor()
  await page.waitForFunction(() => document.querySelector('[data-testid="project-setup"],[data-testid="project-button"]'))
  if (await page.getByTestId('project-setup').isVisible()) {
    await page.getByTestId('project-setup').click()
    const form = page.getByTestId('project-form')
    await form.waitFor()
    assert.equal(await page.getByTestId('project-name').inputValue(), 'proj')
    await page.getByTestId('project-save').click()
    await form.waitFor({ state: 'detached' })
    await waitLabel(page, 'proj')
  }
  // The project list floats over the sidebar: opening it moves nothing below.
  const newTop = () => page.getByTestId('new-session').evaluate((el) => el.getBoundingClientRect().top)
  const topBefore = await newTop()
  await page.getByTestId('project-button').click()
  await page.getByTestId('project-list').waitFor()
  assert.equal(await newTop(), topBefore, 'opening the project list pushed the sidebar down')
  const hasAlpha = await page.getByTestId('project-row').filter({ hasText: 'alpha' }).count()
  if (!hasAlpha) {
    await page.getByTestId('project-add').click()
    await page.getByTestId('project-form').waitFor()
    const path = page.getByTestId('project-path')
    // The dialog leaves room for the candidates: at least three are fully visible.
    await path.fill(projDir.replace(/[^/]+\/?$/, ''))
    const options = page.getByTestId('project-dirs').getByRole('option')
    await until(async () => (await options.count()) >= 3, 10000, 'three directory candidates')
    const seen = await options.evaluateAll((els) =>
      els.slice(0, 3).map((el) => {
        const r = el.getBoundingClientRect()
        return [r.top + 2, r.bottom - 2].every((y) => el.contains(document.elementFromPoint(r.left + r.width / 2, y)))
      }),
    )
    assert.deepEqual(seen, [true, true, true], 'the first three candidates are not clipped')
    await path.fill(join(projDir, 'al'))
    // fs.dirs completes the typed name on the daemon host; Tab accepts it.
    await page.getByTestId('project-dirs').getByText('alpha/').waitFor({ timeout: 10000 })
    await path.press('Tab')
    assert.equal(await path.inputValue(), alphaDir + '/')
    assert.equal(await page.getByTestId('project-name').inputValue(), 'alpha')
    await page.getByTestId('project-save').click()
    await page.getByTestId('project-form').waitFor({ state: 'detached' })
    await waitLabel(page, 'alpha')
  } else {
    await page.keyboard.press('Escape')
  }
}

test('projects, RECENTS threads, Todo and the working sweep', async () => {
  const { context, page, errors } = await open(browser, server.base)
  await ensureProjects(page)

  // Pin "proj": pinned projects come first.
  await page.getByTestId('project-button').click()
  const projRow = page.getByTestId('project-row').filter({ hasText: 'proj' }).filter({ hasNotText: 'alpha' }).first()
  await projRow.hover()
  if (!(await projRow.getByTestId('project-pinned').count())) {
    await projRow.getByTestId('project-more').click()
    await page.getByTestId('menu-pin').click()
    await projRow.getByTestId('project-pinned').waitFor()
  }
  const first = await page.getByTestId('project-row').first().innerText()
  assert.ok(first.includes('proj') && first.includes(projDir.replace(/^.*\//, '')), 'pinned project not first: ' + first)
  await projRow.click()
  await waitLabel(page, 'proj')

  // A conversation, a plan (Todo) and a fork (threaded RECENTS row).
  await page.getByTestId('new-session').click()
  await send(page, 'hi sidebar')
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  await send(page, '/mogu-plan')
  await page.getByTestId('todo').waitFor({ timeout: 15000 })
  assert.deepEqual(
    await page.getByTestId('todo-step').evaluateAll((els) => els.map((e) => e.getAttribute('data-status'))),
    ['completed', 'in_progress', 'pending'],
  )
  // Todo: one line per step, cut with an ellipsis; done is faded, never struck through.
  const goals = await page.getByTestId('todo-goal').evaluateAll((els) =>
    els.map((e) => {
      const s = getComputedStyle(e)
      return { ws: s.whiteSpace, to: s.textOverflow, deco: s.textDecorationLine, h: e.getBoundingClientRect().height, cut: e.scrollWidth > e.clientWidth, color: s.color }
    }),
  )
  for (const g of goals) {
    assert.equal(g.ws, 'nowrap')
    assert.equal(g.to, 'ellipsis')
    assert.equal(g.deco, 'none')
    assert.ok(g.h <= 22, 'a step takes one line: ' + g.h)
  }
  assert.ok(goals[1].cut, 'the long step is cut')
  assert.notEqual(goals[0].color, goals[1].color, 'done steps are faded')
  await page.getByTestId('todo-step').nth(1).hover()
  const todoDetail = page.getByTestId('todo-detail')
  await todoDetail.waitFor({ timeout: 3000 })
  assert.match(await todoDetail.innerText(), /keep every geometry rule identical to the original implementation/)
  assert.match(await todoDetail.innerText(), /In progress/)
  const todoHoverShot = await shot(page, 'sidebar-desktop-todo-hover')
  await page.getByTestId('new-session').hover()
  await todoDetail.waitFor({ state: 'detached', timeout: 3000 })

  // One RECENTS list: no "Open" group; the open session sits on its own history row, once.
  const sidebar = page.getByTestId('sidebar')
  assert.equal(await sidebar.locator('h2').filter({ hasText: /^(Open|已打开)$/ }).count(), 0)
  const activeTab = '[data-testid="open-tab"][data-active="true"]'
  const mine = page.locator('[data-testid="history-row"][data-open="true"]').filter({ has: page.locator(activeTab) })
  await mine.waitFor({ timeout: 10000 })
  assert.equal(await page.locator(activeTab).count(), 1)
  await assertListedOnce(page)

  await send(page, '/mogu-fork')
  // The fixture only writes the child file; the next turn's sessions.changed lists it.
  await page.waitForTimeout(300)
  await send(page, 'after fork')
  const child = page.getByTestId('history-row').filter({ hasText: 'FORKED_CHILD' })
  await child.waitFor({ timeout: 15000 })
  assert.equal(await child.getAttribute('data-depth'), '1')
  const todoShot = await shot(page, 'sidebar-desktop-todo')

  // One text column: project name, "New session", the Recent heading, top-level
  // titles, the Todo heading and the daemon name start on the same line.
  const column = [
    ...(await textLeft(page, '[data-testid="project-name-label"]')),
    ...(await textLeft(page, '[data-testid="new-session-label"]')),
    ...(await textLeft(page, '[data-testid="recent-heading"]')),
    ...(await textLeft(page, '[data-testid="history-row"][data-depth="0"] [data-testid="history-title"]')),
    ...(await textLeft(page, '[data-testid="pinned-row"] [data-testid="entry-title"]')),
    ...(await textLeft(page, '[data-testid="todo-heading"]')),
    ...(await textLeft(page, '[data-testid="todo-goal"]')),
    ...(await textLeft(page, '[data-testid="daemon-name"]')),
  ]
  assert.ok(column.length >= 8 && column.every(Number.isFinite), 'column measured: ' + column)
  assert.ok(Math.max(...column) - Math.min(...column) <= 1, 'one text column: ' + column.map(Math.round).join(', '))
  // Children are indented under their parent.
  const [childLeft] = await textLeft(page, '[data-testid="history-row"][data-depth="1"] [data-testid="history-title"]')
  assert.ok(childLeft > column[0] + 8, 'child indented: ' + childLeft)
  // Hover reveals the actions over the row end; the title does not move or shrink.
  const titleBox = () => child.getByTestId('history-title').evaluate((e) => { const r = e.getBoundingClientRect(); return [r.left, r.width] })
  await page.getByTestId('new-session').hover()
  const before = await titleBox()
  await child.hover()
  await child.getByTestId('history-more').waitFor()
  assert.deepEqual(await titleBox(), before, 'hover moves the title')
  await page.getByTestId('sidebar-footer').hover()
  // The daemon is named at the bottom left; its details never show the token.
  assert.equal((await page.getByTestId('daemon-name').innerText()).trim(), 'localhost')
  // A click opens the switcher: the current daemon with its details, never the token.
  await page.getByTestId('daemon-button').click()
  const daemonPanel = page.getByTestId('daemon-panel')
  const daemonDetail = page.getByTestId('daemon-detail')
  await daemonDetail.waitFor({ timeout: 3000 })
  const dtext = await daemonPanel.innerText()
  assert.match(dtext, /127\.0\.0\.1:\d+/)
  assert.match(await daemonDetail.innerText(), /mogud/)
  assert.ok(!dtext.includes(env.token) && !/token/i.test(await daemonDetail.innerText()), 'no token in the daemon details')
  const daemonShot = await shot(page, 'sidebar-daemon-detail')
  await page.keyboard.press('Escape')
  await daemonPanel.waitFor({ state: 'detached', timeout: 3000 })

  // Rename and delete the fork from its ⋯ menu.
  await child.hover()
  await child.getByTestId('history-more').click()
  await page.getByTestId('menu-rename').click()
  await page.getByTestId('rename-input').fill('Renamed fork')
  await page.getByTestId('rename-save').click()
  const renamed = page.getByTestId('history-row').filter({ hasText: 'Renamed fork' })
  await renamed.waitFor({ timeout: 10000 })
  await renamed.hover()
  await renamed.getByTestId('history-more').click()
  await page.getByTestId('menu-delete').click()
  await page.getByTestId('confirm-yes').click()
  await renamed.waitFor({ state: 'detached', timeout: 10000 })

  // A running session sweeps its title (normal → dim band) on its RECENTS row.
  await send(page, '/mogu-slow')
  const working = page.locator('[data-testid="open-tab"][data-state="working"] .mg-sweep')
  await working.first().waitFor({ timeout: 10000 })
  const sweepShot = await shot(page, 'sidebar-desktop-working')
  await page.getByTestId('stop').click().catch(() => {})

  // Switching projects moves RECENTS: alpha has no sessions yet.
  await chooseProject(page, 'alpha')
  await page.getByText(/No sessions in this project yet|此项目还没有会话/).waitFor({ timeout: 10000 })
  await chooseProject(page, 'proj')
  await page.getByTestId('history-row').first().waitFor({ timeout: 10000 })

  // Resume dialog lists the project's sessions.
  const title = (await page.getByTestId('history-title').first().innerText()).trim()
  await page.getByTestId('open-resume').click()
  await page.getByTestId('resume-filter').fill(title.slice(0, 12))
  await page.getByRole('option').filter({ hasText: title }).first().waitFor()
  await page.getByTestId('resume-filter').fill('zz-no-such-session')
  await page.getByText(/No matching sessions|没有匹配的会话/).waitFor()
  const resumeShot = await shot(page, 'sidebar-desktop-resume')
  await page.keyboard.press('Escape')

  // A new draft is pinned on top; the other open session keeps a dot and closes with ×.
  await page.getByTestId('new-session').click()
  const firstRow = page.getByTestId('history').locator('li').first()
  assert.equal(await firstRow.getAttribute('data-testid'), 'pinned-row')
  assert.equal(await firstRow.getByTestId('open-tab').getAttribute('data-active'), 'true')
  const other = page.locator('[data-testid="history-row"][data-open="true"]').filter({ has: page.locator('[data-testid="open-tab"][data-active="false"]') }).first()
  await other.getByTestId('open-dot').waitFor()
  const file = await other.getByTestId('open-tab').getAttribute('title')
  await assertListedOnce(page)
  const tabsBefore = await page.getByTestId('open-tab').count()
  await other.hover()
  await other.getByTestId('tab-close').click()
  await until(async () => (await page.getByTestId('open-tab').count()) === tabsBefore - 1, 5000, 'tab closed')
  // Closed, it stays in the history as a plain row.
  await page.locator('[data-testid="history-row"]:not([data-open])').filter({ has: page.locator(`button[title="${file}"]`) }).waitFor({ timeout: 5000 })
  await assertListedOnce(page)
  const listShot = await shot(page, 'sidebar-desktop-recents')

  assert.deepEqual(errors, [])
  console.log('screenshots', todoShot, todoHoverShot, daemonShot, sweepShot, resumeShot, listShot)
  await context.close()
})

test('two pages choose projects independently', async () => {
  // Same browser profile (shared localStorage), two pages on one daemon.
  const { context, page: a, errors } = await open(browser, server.base)
  await ensureProjects(a)
  await chooseProject(a, 'proj')
  const b = await context.newPage()
  b.on('pageerror', (e) => errors.push(String(e)))
  // The token lives in each tab's sessionStorage: the new page connects too.
  await b.goto(connectURL(server.base))
  await b.getByTestId('sidebar').waitFor({ timeout: 15000 })
  await waitLabel(b, 'proj')
  await chooseProject(b, 'alpha')
  // B used alpha (projects.changed reorders the shared list): A stays on proj.
  await a.waitForTimeout(500)
  assert.equal((await label(a).innerText()).trim(), 'proj')
  await chooseProject(a, 'alpha')
  await chooseProject(b, 'proj')
  await a.waitForTimeout(500)
  assert.equal((await label(a).innerText()).trim(), 'alpha')
  assert.equal((await label(b).innerText()).trim(), 'proj')
  const shotA = await shot(a, 'sidebar-two-pages-a')
  const shotB = await shot(b, 'sidebar-two-pages-b')
  assert.deepEqual(errors, [])
  console.log('screenshots', shotA, shotB)
  await context.close()
})

test('dark theme and the phone drawer', async () => {
  const dark = await open(browser, server.base, { width: 1440, height: 900 }, { colorScheme: 'dark' })
  await dark.page.getByTestId('sidebar').waitFor()
  await dark.page.getByTestId('history-row').first().waitFor({ timeout: 10000 })
  const darkListShot = await shot(dark.page, 'sidebar-desktop-dark-recents')
  await dark.page.getByTestId('project-button').click()
  await dark.page.getByTestId('project-list').waitFor()
  const darkShot = await shot(dark.page, 'sidebar-desktop-dark')
  assert.deepEqual(dark.errors, [])
  await dark.context.close()

  const { context, page, errors } = await open(browser, server.base, { width: 390, height: 844 })
  await page.getByRole('button', { name: /sidebar|侧栏/ }).click()
  await page.getByTestId('new-session').waitFor()
  await page.getByTestId('project-button').click()
  await page.getByTestId('project-list').waitFor()
  await page.waitForTimeout(300)
  const drawerShot = await shot(page, 'sidebar-mobile-drawer')
  await page.keyboard.press('Escape')
  // Choosing a session closes the drawer.
  await page.getByTestId('open-tab').first().click()
  await page.waitForFunction(() => document.querySelector('aside[aria-hidden="true"]'), null, { timeout: 5000 })
  const closedShot = await shot(page, 'sidebar-mobile-closed')
  assert.deepEqual(errors, [])
  console.log('screenshots', darkListShot, darkShot, drawerShot, closedShot)
  await context.close()
})

/** PLANS are injected into the usage.plans reply: the sandbox daemon runs with --no-plan-usage. */
const PLANS = () => [
  { label: 'Codex', short: 'Cx', remainingPercent: 62, resetAt: Date.now() + 2 * 86_400_000 + 5 * 3_600_000 },
  { label: 'Claude', short: 'Cl', remainingPercent: 18, resetAt: Date.now() + 5 * 3_600_000 + 12 * 60_000 },
  { label: 'Opus', short: 'Op', remainingPercent: 7 },
  { label: 'Sonnet', short: 'So' }, // unknown share: never shown
]

/** usagePage opens a page whose usage.plans answer carries PLANS. */
async function usagePage(viewport, colorScheme, sidebarWidth) {
  const context = await browser.newContext({ viewport, deviceScaleFactor: 1, colorScheme, locale: 'en-US' })
  if (sidebarWidth) await context.addInitScript(widthInit(sidebarWidth), sidebarWidth)
  const errors = []
  await context.routeWebSocket(/\/ws/, (ws) => {
    const server = ws.connectToServer()
    let usageId = -1
    ws.onMessage((m) => {
      try {
        const f = JSON.parse(String(m))
        if (f.method === 'usage.plans') usageId = f.id
      } catch {}
      server.send(m)
    })
    server.onMessage((m) => {
      try {
        const f = JSON.parse(String(m))
        if (f.id === usageId && f.result) return ws.send(JSON.stringify({ id: f.id, result: { plans: PLANS() } }))
      } catch {}
      ws.send(m)
    })
  })
  const page = await context.newPage()
  page.on('pageerror', (e) => errors.push(String(e)))
  page.on('console', (m) => {
    if (m.type() === 'error') errors.push(m.text())
    if (env.token && m.text().includes(env.token)) errors.push('token in the console')
  })
  await page.goto(connectURL(server.base))
  await page.getByTestId('composer-input').waitFor({ timeout: 15000 })
  return { context, page, errors }
}

test('sidebar widths: narrow, default and wide stay aligned', async () => {
  const shots = []
  for (const [width, scheme] of [[220, 'light'], [288, 'dark'], [420, 'light']]) {
    const { context, page, errors } = await usagePage({ width: 1440, height: 900 }, scheme, width)
    await page.getByTestId('sidebar').waitFor()
    await page.getByTestId('plan-usage').waitFor({ timeout: 10000 })
    await page.getByTestId('history-row').first().waitFor({ timeout: 10000 })
    await page.waitForFunction((w) => Math.abs(document.querySelector('[data-testid="sidebar"]').getBoundingClientRect().width - w) <= 1.5, width, { timeout: 5000 })
    await noOverflow(page, width + 'px')
    // The daemon name keeps its room; extra plans fold into "+N" when narrow.
    const nameWidth = await page.getByTestId('daemon-info').evaluate((e) => e.getBoundingClientRect().width)
    assert.ok(nameWidth >= 70, width + 'px: daemon name squeezed to ' + nameWidth)
    const more = await page.getByTestId('plan-ring-more').count()
    assert.equal(more, width === 220 ? 1 : 0, width + 'px: +N ring')
    const column = [
      ...(await textLeft(page, '[data-testid="project-name-label"]')),
      ...(await textLeft(page, '[data-testid="new-session-label"]')),
      ...(await textLeft(page, '[data-testid="recent-heading"]')),
      ...(await textLeft(page, '[data-testid="daemon-name"]')),
    ]
    assert.ok(Math.max(...column) - Math.min(...column) <= 1, width + 'px column: ' + column)
    shots.push(await shot(page, 'sidebar-width-' + width + '-' + scheme))
    assert.deepEqual(errors, [])
    await context.close()
  }
  console.log('screenshots', ...shots)
})

test('plan usage rings and their details', async () => {
  const shots = []
  for (const scheme of ['light', 'dark']) {
    const { context, page, errors } = await usagePage({ width: 1440, height: 900 }, scheme)
    const usage = page.getByTestId('plan-usage')
    await usage.waitFor({ timeout: 10000 })
    const rings = page.getByTestId('plan-ring')
    assert.deepEqual(await rings.allInnerTexts(), ['Cx', 'Cl', 'Op'])
    // One ring per plan, its short name inside it; no text outside the rings.
    const inside = await rings.evaluateAll((els) =>
      els.map((e) => {
        const r = e.getBoundingClientRect()
        const l = e.querySelector('span').getBoundingClientRect()
        return e.querySelectorAll('svg').length === 1 && l.left >= r.left && l.right <= r.right && l.top >= r.top && l.bottom <= r.bottom && r.width >= 26 && r.width <= 28
      }),
    )
    assert.deepEqual(inside, [true, true, true])
    assert.equal((await usage.locator('button').innerText()).replace(/\s+/g, ''), 'CxClOp')
    // The daemon is at the left of the footer, the rings and settings at its right.
    const order = await page.getByTestId('sidebar-footer').evaluate((f) =>
      ['daemon-info', 'plan-usage', 'open-settings'].map((id) => f.querySelector('[data-testid="' + id + '"]').getBoundingClientRect().left),
    )
    assert.ok(order[0] < order[1] && order[1] < order[2], 'footer order: ' + order)
    shots.push(await clipShot(page, 'sidebar-usage-rings-' + scheme + '-crop', 'sidebar-footer'))
    assert.deepEqual(await rings.evaluateAll((els) => els.map((e) => e.getAttribute('data-tone'))), ['ok', 'warning', 'danger'])
    // The rings fit the sidebar on one row, aligned.
    const boxes = await rings.evaluateAll((els) => els.map((e) => e.getBoundingClientRect()).map((r) => ({ top: Math.round(r.top), right: r.right })))
    const side = await page.getByTestId('sidebar').evaluate((e) => e.getBoundingClientRect().right)
    assert.equal(new Set(boxes.map((b) => b.top)).size, 1, 'one row')
    assert.ok(boxes.every((b) => b.right <= side), 'inside the sidebar')
    shots.push(await shot(page, 'sidebar-usage-rings-' + scheme))
    await usage.hover()
    const detail = page.getByTestId('plan-usage-detail')
    await detail.waitFor({ timeout: 3000 })
    const text = await detail.innerText()
    for (const s of ['Codex', '62%', 'Claude', '18%', 'Opus', '7%']) assert.ok(text.includes(s), 'detail lacks ' + s)
    assert.ok(!text.includes('Sonnet') && !text.includes('—'), 'unknown plans stay hidden')
    assert.match(text, /2d[45]h/)
    assert.match(text, /[45]h\d+m/)
    assert.equal((text.match(/Resets in/g) ?? []).length, 2, 'no countdown without a reset time')
    shots.push(await shot(page, 'sidebar-usage-detail-' + scheme))
    await page.getByTestId('new-session').hover()
    await detail.waitFor({ state: 'detached', timeout: 3000 })
    assert.deepEqual(errors, [])
    await context.close()
  }

  // Phone: the drawer shows the rings; a tap opens the details.
  const { context, page, errors } = await usagePage({ width: 390, height: 844 }, 'light')
  await page.getByRole('button', { name: /sidebar|侧栏/ }).click()
  await page.getByTestId('new-session').waitFor()
  const usage = page.getByTestId('plan-usage')
  await usage.waitFor({ timeout: 10000 })
  await page.waitForTimeout(300)
  shots.push(await shot(page, 'sidebar-mobile-usage'))
  await usage.locator('button').first().tap().catch(() => usage.locator('button').first().click())
  await page.getByTestId('plan-usage-detail').waitFor({ timeout: 3000 })
  const box = await page.getByTestId('plan-usage-detail').evaluate((e) => {
    const r = e.parentElement.getBoundingClientRect()
    return { left: r.left, right: r.right }
  })
  assert.ok(box.left >= 0 && box.right <= 390, 'the details fit the phone screen')
  shots.push(await shot(page, 'sidebar-mobile-usage-detail'))
  assert.deepEqual(errors, [])
  console.log('screenshots', ...shots)
  await context.close()
})

/** rectsOf returns the visible boxes of the row's details and of its actions. */
async function rowBoxes(li) {
  return li.evaluate((el) => {
    const box = (sel) =>
      [...el.querySelectorAll(sel)]
        .filter((n) => {
          const s = getComputedStyle(n)
          const r = n.getBoundingClientRect()
          for (let a = n; a && a !== el; a = a.parentElement) if (+getComputedStyle(a).opacity === 0) return false
          return s.visibility !== 'hidden' && s.display !== 'none' && r.width > 0 && r.height > 0
        })
        .map((n) => {
          const r = n.getBoundingClientRect()
          return { id: n.getAttribute('data-testid'), left: r.left, right: r.right, top: r.top, bottom: r.bottom }
        })
    return {
      meta: box('[data-testid="row-project"], [data-testid="history-time"], [data-testid="open-dot"], [data-testid="unread-dot"]'),
      actions: box('[data-testid="tab-close"], [data-testid="tab-more"], [data-testid="history-more"]'),
    }
  })
}

function assertApart({ meta, actions }, what) {
  for (const m of meta)
    for (const a of actions) {
      const hit = m.left < a.right - 0.5 && a.left < m.right - 0.5 && m.top < a.bottom - 0.5 && a.top < m.bottom - 0.5
      assert.ok(!hit, `${what}: ${m.id} ${Math.round(m.left)}–${Math.round(m.right)} overlaps ${a.id} ${Math.round(a.left)}–${Math.round(a.right)}`)
    }
}

test("another project's session: its name never meets the row actions", async () => {
  const { context, page, errors } = await open(browser, server.base)
  await ensureProjects(page)
  await chooseProject(page, 'alpha')
  await page.getByTestId('new-session').click()
  await send(page, 'elsewhere probe')
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  await chooseProject(page, 'proj')
  const li = page.getByTestId('history').locator(':scope > li').filter({ has: page.getByTestId('row-project') }).first()
  await li.waitFor({ timeout: 10000 })
  assert.equal((await li.getByTestId('row-project').innerText()).trim(), 'alpha')
  const title = li.getByTestId('entry-title')
  const before = await title.boundingBox()

  // At rest the project name shows and no action does.
  await page.mouse.move(900, 450)
  await page.waitForTimeout(250)
  const rest = await rowBoxes(li)
  assert.equal(rest.meta.some((m) => m.id === 'row-project'), true, 'project name visible at rest')
  assert.deepEqual(rest.actions, [])

  // Hover: the actions take the end, the details give way; the title stays put.
  await li.hover()
  await page.waitForTimeout(250)
  const hovered = await rowBoxes(li)
  assert.ok(hovered.actions.length >= 2, 'close and menu shown on hover')
  assertApart(hovered, 'hover')
  assert.deepEqual(await title.boundingBox(), before, 'the title does not move on hover')
  const hoverShot = await shot(page, 'sidebar-elsewhere-hover')

  // Keyboard focus.
  await page.mouse.move(900, 450)
  await li.locator(':scope > button').focus()
  await page.waitForTimeout(250)
  assertApart(await rowBoxes(li), 'focus')

  // Menu open, pointer elsewhere.
  await li.hover()
  await li.getByTestId('tab-more').click()
  await page.mouse.move(900, 450)
  await page.waitForTimeout(250)
  const menuOpen = await rowBoxes(li)
  assert.ok(menuOpen.actions.length >= 1, 'actions stay while the menu is open')
  assertApart(menuOpen, 'menu open')
  const menuShot = await shot(page, 'sidebar-elsewhere-menu')
  await page.keyboard.press('Escape')

  // Dark theme.
  await page.emulateMedia({ colorScheme: 'dark' })
  await li.hover()
  await page.waitForTimeout(250)
  assertApart(await rowBoxes(li), 'dark hover')
  const darkShot = await shot(page, 'sidebar-elsewhere-hover-dark')

  // Phone: actions always show; the details stay clear of them.
  await page.emulateMedia({ colorScheme: 'light' })
  await page.setViewportSize({ width: 390, height: 844 })
  await page.getByRole('button', { name: /sidebar|侧栏/ }).click()
  await page.getByTestId('new-session').waitFor()
  await page.waitForTimeout(300)
  const phone = await rowBoxes(li)
  assert.equal(phone.meta.some((m) => m.id === 'row-project'), true, 'project name visible on phones')
  assert.ok(phone.actions.length >= 1, 'menu always shown on phones')
  assertApart(phone, 'phone')
  const phoneShot = await shot(page, 'sidebar-elsewhere-phone')

  assert.deepEqual(errors, [])
  console.log('screenshots', hoverShot, menuShot, darkShot, phoneShot)
  await context.close()
})
