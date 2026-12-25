// Sidebar: projects (set up, add with path completion, pin, switch), RECENTS
// (history threads with rename/delete and paging), ACTIVE (local membership
// and live work, any project, with state dots and an instant close),
// the working sweep, plan usage rings,
// two pages choosing projects independently, and the phone drawer.
// Run: scripts/e2e.sh e2e/sidebar.spec.mjs
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { randomBytes } from 'node:crypto'
import { mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { afterLayout, browserFixture, closeSettings, env, holdRow, send, sendSettled, shot, waitBeforeDeadline, waitForPalette } from './helpers.mjs'

const sandbox = process.env.MOGU_E2E ?? ''
const projDir = join(sandbox, 'proj')
const alphaDir = join(projDir, 'alpha')

const site = browserFixture(() => {
  assert.ok(sandbox && sandbox === process.env.MOGU_TEST_DIR, 'run through scripts/e2e.sh')
  mkdirSync(alphaDir, { recursive: true })
})

const viewed = '[data-testid="active-entry"][data-active="true"]'
const label = (page) => page.getByTestId('project-name-label')
const projectRow = (page, name) => page.getByTestId('project-row').filter({ has: page.getByText(name, { exact: true }) })

// Each fake Pi must stream before the test can release its own turn.
async function startStream(t, page) {
  const id = randomBytes(16).toString('hex')
  const name = 'hold-slow-' + id
  const gate = join(sandbox, name)
  writeFileSync(gate, '', { flag: 'wx' })
  const finish = () => rmSync(gate, { force: true })
  t.after(finish)
  await send(page, '/mogu-gated-slow ' + id)
  await page.getByTestId('transcript').getByText(name).waitFor({ timeout: 10000 })
  await page.getByTestId('stop').waitFor({ timeout: 10000 })
  return finish
}

async function openDrawer(page, touch = false) {
  if (touch) await page.getByTestId('show-sidebar').tap()
  else await page.getByRole('button', { name: /sidebar|侧栏/ }).click()
  await page.getByTestId('new-session').waitFor()
  await page.waitForFunction(() => {
    const box = document.querySelector('aside[aria-hidden="false"]')?.getBoundingClientRect()
    return box?.width > 0 && box.left >= 0 && box.right <= innerWidth
  }, null, { timeout: 5000 })
}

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

async function clipShot(page, name, testid) {
  if (!env.shots) return
  const box = await page.getByTestId(testid).boundingBox()
  const path = join(env.shots, name + '.png')
  await page.screenshot({ path, clip: { x: box.x, y: Math.max(0, box.y - 4), width: box.width, height: box.height + 8 }, scale: 'device' })
}

async function waitLabel(page, name) {
  await page.waitForFunction((n) => document.querySelector('[data-testid="project-name-label"]')?.textContent?.trim() === n, name, { timeout: 10000 })
}

async function chooseProject(page, name) {
  if (!(await page.getByTestId('project-list').isVisible())) await page.getByTestId('project-button').click()
  await projectRow(page, name).click()
  await waitLabel(page, name)
}

async function pinProject(page, pinned) {
  const row = projectRow(page, 'proj')
  await row.hover()
  const badge = row.getByTestId('project-pinned')
  if (await badge.isVisible() === pinned) return false
  await row.getByTestId('project-more').click()
  await page.getByTestId('menu-pin').click()
  await badge.waitFor({ state: pinned ? 'visible' : 'detached' })
  return true
}

async function checkProjectRow(page) {
  const [row, search, add] = await Promise.all(['project-button', 'open-resume', 'new-session'].map(id => page.getByTestId(id).boundingBox()))
  const home = await page.getByTestId('open-home').boundingBox()
  assert.ok(Math.abs(search.y + search.height / 2 - (row.y + row.height / 2)) <= 1)
  assert.ok(row.x + row.width <= search.x && add.y >= search.y + search.height)
  assert.ok(home.y >= add.y + add.height && add.width >= row.width + search.width)
  assert.equal(home.width, add.width)
}

/** Makes sure "proj" and "alpha" exist, whatever ran before in this sandbox. */
async function ensureProjects(page, select) {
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
  const newTop = () => page.getByTestId('sidebar-list').evaluate((el) => el.getBoundingClientRect().top)
  await checkProjectRow(page)
  const topBefore = await newTop()
  await page.getByTestId('project-button').click()
  await page.getByTestId('project-list').waitFor()
  assert.equal(await newTop(), topBefore, 'opening the project list pushed the sidebar down')
  if (!(await projectRow(page, 'alpha').count())) {
    await page.getByTestId('project-add').click()
    await page.getByTestId('project-form').waitFor()
    const path = page.getByTestId('project-path')
    // The dialog leaves room for the candidates: at least three are fully visible.
    await path.fill(projDir.replace(/[^/]+\/?$/, ''))
    const options = page.getByTestId('project-dirs').getByRole('option')
    await waitBeforeDeadline(async () => (await options.count()) >= 3, 10000, 'three directory candidates')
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
  } else if (!select) {
    await page.keyboard.press('Escape')
  }
  if (select) await chooseProject(page, select)
}

test('projects, RECENTS threads and the working sweep', async t => {
  // A legacy placement preference must not add a sidebar panel.
  const { context, page, errors } = await site.open(undefined, { prefs: { todosPosition: 'sidebar' } })
  t.after(() => context.close())
  await ensureProjects(page)

  // Pin "proj": pinned projects come first.
  await page.getByTestId('project-button').click()
  await pinProject(page, true)
  assert.equal(await page.getByTestId('project-row').first().getByTitle(projDir, { exact: true }).count(), 1, 'pinned project not first')
  await chooseProject(page, 'proj')

  // A conversation and a fork (threaded RECENTS row).
  const viewedFile = await newSavedSession(page, 'hi sidebar')
  await checkNarrowTitle(page.locator(viewed), null)
  assert.equal(await page.getByTestId('sidebar').getByTestId('todo').count(), 0)

  // RECENTS never marks the viewed session; its ACTIVE row is the highlighted one.
  const sidebar = page.getByTestId('sidebar')
  assert.equal(await sidebar.locator('h2').filter({ hasText: /^(Open|已打开)$/ }).count(), 0)
  await page.locator(viewed).waitFor({ timeout: 10000 })
  assert.equal(await page.locator(viewed).count(), 1)
  const mine = recentRowOf(page, viewedFile)
  await mine.waitFor({ timeout: 10000 })
  assert.equal(await page.getByTestId('history').locator('[aria-current], .bg-selected').count(), 0, 'RECENTS has no highlighted row')
  await assertListedOnce(page)

  await send(page, '/mogu-fork')
  // The next send is enabled only after the fork submission finishes.
  await page.getByTestId('composer-input').fill('after fork')
  await page.getByTestId('send').click({ timeout: 10000 })
  const child = page.getByTestId('history-row').filter({ hasText: 'FORKED_CHILD' })
  await child.waitFor({ timeout: 15000 })
  const childFile = await child.getByTestId('session-entry').getAttribute('title')
  assert.match(childFile, /-FORKED_CHILD\.jsonl$/)
  // Unopened Pi rows may show the authenticated locator rather than a native
  // display name. Neither is the child prompt or text copied from the parent.
  assert.ok(['FORKED_CHILD', childFile.split('/').at(-1)].includes((await child.getByTestId('history-title').innerText()).trim()))
  assert.equal(await child.getAttribute('data-depth'), '1')
  await shot(page, 'sidebar-desktop-fork')

  // Section headings and row leading icons share one inset; active and root session titles share one column.
  const column = await textLeft(page, '[data-testid="history-row"][data-depth="0"] [data-testid="history-title"]')
  const [recentLeft] = await textLeft(page, '[data-testid="recent-label"]')
  const [activeLeft] = await textLeft(page, '[data-testid="active-label"]')
  assert.equal(activeLeft, recentLeft)
  const activeBrands = await page.locator('[data-testid="active-row"] [data-testid="session-brand"]').evaluateAll(els => els.map(e => Math.round(e.getBoundingClientRect().left)))
  const rootBrands = await page.locator('[data-testid="history-row"][data-depth="0"] [data-testid="session-brand"]').evaluateAll(els => els.map(e => Math.round(e.getBoundingClientRect().left)))
  assert.ok(activeBrands.length > 0 && activeBrands.every(x => x === activeLeft), 'active brand aligned with Active: ' + activeBrands)
  assert.ok(rootBrands.length > 0 && rootBrands.every(x => x === recentLeft), 'root brand aligned with Recent: ' + rootBrands)
  const activeTitles = await textLeft(page, '[data-testid="active-title"]')
  assert.ok(column.length > 0, 'a root session is present')
  assert.ok(column[0] > recentLeft, 'root title offset past brand icon')
  assert.ok(activeTitles.every(x => x === column[0]), 'active titles aligned with root history titles')
  for (const left of column) assert.equal(left, column[0], 'root titles share one column')
  // Children are indented under their parent.
  const [childLeft] = await textLeft(page, '[data-testid="history-row"][data-depth="1"] [data-testid="history-title"]')
  assert.ok(childLeft > column[0] + 8, 'child indented: ' + childLeft)
  // Hover reveals the actions over the row end; the title does not move or shrink.
  const titleBox = () => child.getByTestId('history-title').evaluate((e) => { const r = e.getBoundingClientRect(); return [r.left, r.width] })
  await page.getByTestId('new-session').hover()
  const before = await titleBox()
  const time = child.getByTestId('history-time')
  const actions = child.getByTestId('row-actions')
  const opacity = () => actions.evaluate(el => getComputedStyle(el).opacity)
  assert.ok(await time.isVisible())
  assert.equal(await opacity(), '0')
  await child.getByTestId('session-entry').focus()
  assert.ok(!await time.isVisible())
  assert.equal(await opacity(), '1')
  await page.getByTestId('new-session').focus()
  await child.hover()
  await child.getByTestId('history-more').waitFor()
  assert.ok(!await time.isVisible())
  assert.equal(await opacity(), '1')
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
  await shot(page, 'sidebar-daemon-detail')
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

  // A search result's menu never opens the session. Escape dismisses just
  // the menu or its confirmation; the picker and filter stay in place.
  await page.getByTestId('open-resume').click()
  const filter = page.getByTestId('resume-filter')
  await filter.fill('Renamed fork')
  const more = page.getByTestId('resume-more')
  await more.waitFor()
  await filter.press('Shift+F10')
  await page.getByTestId('menu-archive').waitFor()
  await page.keyboard.press('Escape')
  await page.getByRole('menu').waitFor({ state: 'detached' })
  await more.click()
  await page.getByTestId('menu-archive').click()
  await page.getByTestId('confirm-yes').waitFor()
  await page.keyboard.press('Escape')
  await page.getByTestId('confirm-yes').waitFor({ state: 'detached' })
  await more.click()
  await page.getByTestId('menu-archive').click()
  await page.getByTestId('confirm-yes').click()
  await renamed.waitFor({ state: 'detached' })
  await page.getByTestId('resume-archived').click()
  await more.click()
  await page.getByTestId('menu-rename').click()
  await page.getByTestId('rename-input').fill('Renamed fork archived')
  await page.getByTestId('rename-save').click()
  await page.getByRole('option').filter({ hasText: 'Renamed fork archived' }).waitFor()
  await more.click()
  await page.getByTestId('menu-restore').click()
  await renamed.waitFor()
  await page.getByText(/No matching sessions|没有匹配的会话/).waitFor()
  assert.equal(await filter.inputValue(), 'Renamed fork')
  assert.equal(await page.getByTestId('resume-archived').getAttribute('aria-pressed'), 'true')
  await page.keyboard.press('Escape')
  await renamed.hover()
  await renamed.getByTestId('history-more').click()
  await page.getByTestId('menu-delete').click()
  await page.getByTestId('confirm-yes').click()
  await renamed.waitFor({ state: 'detached', timeout: 10000 })

  // A running session sweeps its title (normal → dim band) on its RECENTS row.
  await startStream(t, page)
  const working = page.locator('[data-testid="session-entry"][data-state="working"] .mg-sweep')
  await working.first().waitFor({ timeout: 10000 })
  await shot(page, 'sidebar-desktop-working')
  await page.getByTestId('stop').click()

  // Switching projects moves RECENTS: alpha has no sessions yet.
  await chooseProject(page, 'alpha')
  await page.getByText(/No sessions found|暂未找到会话/).waitFor({ timeout: 10000 })
  await chooseProject(page, 'proj')
  await page.getByTestId('history-row').first().waitFor({ timeout: 10000 })

  // Resume dialog lists the project's sessions.
  const title = (await page.getByTestId('history-title').first().innerText()).trim()
  await page.getByTestId('open-resume').click()
  await page.getByTestId('resume-filter').fill(title.slice(0, 12))
  await page.getByRole('option').filter({ hasText: title }).first().waitFor()
  await page.getByTestId('resume-filter').fill('zz-no-such-session')
  await page.getByText(/No matching sessions|没有匹配的会话/).waitFor()
  await shot(page, 'sidebar-desktop-resume')
  await page.keyboard.press('Escape')

  // ACTIVE above RECENTS: the sessions viewed in this page. New session is not a row.
  const left = (await page.locator(viewed).getAttribute('title')) ?? ''
  const order = await page.evaluate(() => document.querySelector('[data-testid="active"]').compareDocumentPosition(document.querySelector('[data-testid="history"]')) & Node.DOCUMENT_POSITION_FOLLOWING)
  assert.ok(order, 'ACTIVE sits above RECENTS')
  assert.match(await page.getByTestId('active-label').innerText(), /^(Active|活跃会话)$/)
  // Only ACTIVE shows a count. Both headings fold their lists.
  assert.equal(await page.getByTestId('active-count').innerText(), String(await page.getByTestId('active-row').count()))
  assert.equal(await page.getByTestId('recent-count').count(), 0)
  // The viewed row: a quiet background; its title keeps the normal weight.
  const viewedTitle = await page.locator('[data-testid="active-row"]:has([data-active="true"]) [data-testid="active-title"]').evaluate((e) => getComputedStyle(e).fontWeight)
  assert.ok(Number(viewedTitle) < 500, 'the viewed title is bold: ' + viewedTitle)
  await checkProjectRow(page)
  await page.mouse.move(700, 450)
  const idleBg = await page.getByTestId('new-session').evaluate((el) => getComputedStyle(el).backgroundColor)
  assert.equal(idleBg, 'rgba(0, 0, 0, 0)')
  assert.ok(await page.getByTestId('new-session').evaluate(el =>
    el.nextElementSibling.matches('[data-testid="open-home"]') &&
    getComputedStyle(el.parentElement).backgroundColor === 'rgba(0, 0, 0, 0)'))
  await page.getByTestId('new-session').click()
  assert.equal(await page.getByTestId('new-session').getAttribute('data-active'), 'true')
  await page.mouse.move(700, 450)
  const plain = await page.getByTestId('new-session').evaluate((el) => getComputedStyle(el).backgroundColor)
  assert.notEqual(plain, idleBg, 'New session has a selected state')
  assert.equal(await page.locator(viewed).count(), 0)
  assert.equal(await page.locator('[data-testid="tab-close"], [data-testid="open-dot"], [data-testid="open-tab"], [data-testid="pinned-row"]').count(), 0)
  assert.doesNotMatch(await sidebar.innerText(), /标签|\btabs?\b/i)
  const leftRow = recentRowOf(page, left)
  await leftRow.waitFor({ timeout: 5000 })
  const leftActive = activeRowOf(page, left)
  await leftActive.waitFor({ timeout: 5000 })
  await assertListedOnce(page)
  // The New session keeps its text while another session is viewed.
  await page.getByTestId('composer-input').fill('NEW_SESSION_TEXT')
  await leftActive.getByTestId('active-entry').click()
  await waitBeforeDeadline(async () => (await page.getByTestId('composer-input').inputValue()) !== 'NEW_SESSION_TEXT', 5000, 'the session is viewed')
  const orderBefore = await activeFiles(page)
  assert.equal(new Set(orderBefore).size, orderBefore.length, 'listed once: ' + orderBefore)
  // ACTIVE marks are temporary: a running session has a trailing spinner; a run
  // that ends while you look elsewhere gets a green check in the spinner's
  // place until it is viewed.
  // Abort pauses queued inputs, not a new next on an idle, empty queue.
  const finish = await startStream(t, page)
  await page.getByTestId('new-session').click()
  assert.equal(await page.getByTestId('composer-input').inputValue(), 'NEW_SESSION_TEXT')
  assert.deepEqual(await activeFiles(page), orderBefore, 'viewing does not reorder ACTIVE')
  await leftActive.getByTestId('active-spinner').waitFor({ timeout: 5000 })
  assert.equal(await leftActive.locator('.mg-sweep').count(), 0)
  const recentSweep = leftRow.locator('.mg-sweep')
  assert.equal(await recentSweep.evaluate((e) => getComputedStyle(e).color), 'rgba(0, 0, 0, 0)', 'the sweep is hidden by a text color')
  assert.equal(await recentSweep.evaluate((e) => e.getAnimations()[0].startTime), 0, 'the sweeps are out of phase')
  assert.equal(await page.getByTestId('sidebar').getByTestId('state-dot').count(), 0, 'no dot while it runs')
  assert.equal(await leftRow.locator('.mg-sweep').count(), 1, 'RECENTS still sweeps a working title')
  await shot(page, 'sidebar-desktop-running-dot')
  finish()
  const done = await doneMark(leftActive)
  await shot(page, 'sidebar-desktop-unread')
  assert.equal(await page.getByTestId('history').getByTestId('state-dot').count(), 0, 'no dots in RECENTS')
  await leftActive.getByTestId('active-entry').click()
  await done.waitFor({ state: 'detached', timeout: 5000 })
  await page.getByTestId('transcript').getByText('SLOW_DONE').waitFor({ timeout: 10000 })
  // Hover shows ×; a click closes at once (no confirmation) and views Home.
  await leftActive.hover()
  const close = leftActive.getByTestId('active-close')
  await close.waitFor()
  await shot(page, 'sidebar-desktop-active-close')
  await close.click()
  await leftActive.waitFor({ state: 'detached', timeout: 5000 })
  assert.equal(await page.getByRole('dialog').count(), 0, 'no confirmation')
  await page.getByTestId('home').waitFor()
  await leftRow.waitFor() // still in RECENTS: nothing was deleted
  // Reloading on New session restores idle summaries without taking focus.
  await leftRow.getByTestId('session-entry').click()
  await leftActive.waitFor({ timeout: 5000 })
  await page.getByTestId('new-session').click()
  assert.equal(await page.getByTestId('composer-input').inputValue(), 'NEW_SESSION_TEXT', 'the New session text is kept in memory')
  await page.reload()
  await page.getByTestId('new-session').waitFor({ timeout: 15000 })
  await waitBeforeDeadline(async () => (await page.getByTestId('new-session').getAttribute('data-active')) === 'true', 10000, 'the New session after a reload')
  assert.equal(await page.locator(viewed).count(), 0, 'no background session takes focus')
  assert.equal(await page.getByTestId('composer-input').inputValue(), '', 'the in-memory New session draft clears on reload')
  await leftActive.waitFor()
  assert.equal(await leftActive.getByTestId('active-entry').getAttribute('data-active'), 'false')
  await leftRow.getByTestId('session-entry').click()
  await leftActive.waitFor({ timeout: 5000 })
  await page.getByTestId('new-session').click()
  await page.getByTestId('composer-input').fill('')
  await shot(page, 'sidebar-desktop-recents')

  assert.deepEqual(errors, [])
})

test('RECENTS can return to five entries before or after loading the last page', async t => {
  const rows = Array.from({ length: 21 }, (_, i) => ({ logicalId: 'recent-' + i, name: 'Session ' + i, cwd: projDir, modified: 30 - i }))
  const { context, page } = await site.open({ width: 1024, height: 580 }, { routeRPC: () => ({
    request({ id, method, params }) {
      if (method === 'projects.list') return { id, result: { projects: [{ name: 'proj', cwd: projDir }] } }
      if (method !== 'sessions.list' || !params.projectCwd || params.logicalIds) return
      return { id, result: params.cursor ? { sessions: rows.slice(20), total: 21 } : { sessions: rows.slice(0, 20), next: '2', total: 21 } }
    },
  }) })
  t.after(() => context.close())
  const list = page.getByTestId('recent-list')
  const left = list.getByTestId('recent-load-more')
  const right = list.getByTestId('recent-collapse')
  const count = () => list.getByTestId('history-row').count()
  await left.waitFor({ timeout: 5000 })
  assert.equal(await count(), 5)
  assert.equal(await right.count(), 0)
  await left.click()
  await right.scrollIntoViewIfNeeded()
  const a = await left.boundingBox(), b = await right.boundingBox()
  assert.ok(a.y === b.y && a.x + a.width <= b.x && b.x + b.width === (await list.boundingBox()).x + (await list.boundingBox()).width)
  assert.equal(await right.locator('svg').count(), 0)
  assert.equal(await count(), 20)
  await shot(page, 'sidebar-recent-partial')
  await right.click()
  assert.equal(await count(), 5)
  assert.equal(await list.evaluate(el => el.scrollTop), 0)
  await left.click()
  await left.click()
  await waitBeforeDeadline(async () => (await count()) === 21, 5000, 'last page')
  assert.equal(await right.count(), 0)
  assert.match(await left.innerText(), /Show less|收起/)
  assert.equal(await left.locator('svg').count(), 1)
  await left.click()
  assert.equal(await count(), 5)
  assert.equal(await list.evaluate(el => el.scrollTop), 0)
})

test('resume opens the keyboard selection after an older parent arrives on page two', async t => {
  const sessions = Array.from({ length: 20 }, (_, i) => ({
    logicalId: 's' + i, name: 'Session ' + i, cwd: '/p', modified: 30 - i,
    parentLogicalId: i === 0 ? 'parent' : undefined,
  }))
  let opened
  const { promise: second, resolve: release } = Promise.withResolvers()
  const { context, page } = await site.open(undefined, { routeRPC: () => ({
    async request({ id, method, params }) {
      if (method === 'session.open') {
        opened = params.logicalId
        return { id, error: { code: 'not_found', message: 'fixture' } }
      }
      if (method !== 'sessions.list' || params.projectCwd || params.logicalIds) return
      if (!params.cursor) return { id, result: { total: 21, next: 'page2', sessions } }
      await second
      return { id, result: { total: 21, sessions: [{ logicalId: 'parent', name: 'Parent', cwd: '/p', modified: 2 }] } }
    },
  }) })
  t.after(() => { release(); return context.close() })
  await page.getByTestId('open-resume').click()
  await page.getByTestId('resume-all').click()
  const list = page.getByRole('listbox')
  const input = page.getByTestId('resume-filter')
  await list.getByRole('option').nth(19).waitFor({ state: 'attached' })
  const thumb = page.getByTestId('resume-scroll-thumb')
  await thumb.waitFor({ timeout: 3000 })
  const initial = await thumb.boundingBox()
  assert.equal(initial.width, 3)
  assert.equal(await list.evaluate(el => el.offsetWidth - el.clientWidth), 0)
  for (let i = 0; i < 17; i++) await input.press('ArrowDown')
  await waitBeforeDeadline(async () => (await thumb.boundingBox()).y > initial.y, 3000, 'search thumb tracks keyboard navigation')
  const selected = list.locator('[aria-selected="true"]')
  assert.match(await selected.innerText(), /Session 17/)
  release()
  await list.getByRole('option').nth(20).waitFor({ state: 'attached' })
  assert.match(await selected.innerText(), /Session 17/)
  await input.press('Enter')
  await waitBeforeDeadline(() => !!opened, 5000, 'session.open')
  assert.equal(opened, 's17')
})

test('resume keeps its geometry during loads and clears the entire archive', async () => {
  const deleted = []
  const longBackend = 'instance-with-a-very-long-name-'.repeat(4)
  const discovery = ['pi-one', 'pi-two', 'codex', longBackend].map(instance => ({ instance }))
  const archived = [
    { logicalId: 'a', name: 'Alpha', file: '/fixture/a', cwd: '/p' },
    { logicalId: 'b', name: 'Beta', deleteAll: 'members', cwd: '/other' },
  ]
  const { promise: slow, resolve: release } = Promise.withResolvers()
  const { context, page, errors } = await site.open({ width: 1280, height: 850 }, { routeRPC: () => ({
    async request({ method, params, id }) {
      if (method === 'sessions.delete') {
        deleted.push(params)
        return { id, result: {} }
      }
      if (method !== 'sessions.list' || params.limit !== 20 || !params.indexed) return
      if (params.hidden) {
        const sessions = archived.filter(s => !deleted.some(d => d.archivedId === s.logicalId)
          && (!params.query || s.name.includes(params.query)))
        return { id, result: { sessions, total: sessions.length } }
      }
      if (!params.projectCwd) await slow
      const sessions = params.projectCwd ? [] : Array.from({ length: params.limit }, (_, i) => ({
        logicalId: 'session-' + i, name: 'Session ' + i, cwd: '/p', source: i ? 'pi-one' : longBackend,
      })).filter(s => !params.source || s.source === params.source)
      return { id, result: { sessions, discovery, total: sessions.length } }
    },
  }) })
  try {
    await ensureProjects(page)
    await page.getByTestId('open-resume').click()
    const dialog = page.getByRole('dialog').filter({ has: page.getByTestId('resume-filter') })
    const list = dialog.getByRole('listbox')
    await list.waitFor()
    const bounds = await dialog.boundingBox()
    const filterFocused = () => dialog.getByTestId('resume-filter').evaluate(el => document.activeElement === el)
    assert.equal(await filterFocused(), false, 'browsing sessions does not focus the search box')
    await page.getByTestId('resume-all').click()
    await page.getByTestId('resume-skeleton').waitFor()
    assert.equal(await filterFocused(), false, 'switching scopes does not move focus to search')
    assert.deepEqual(await dialog.boundingBox(), bounds)
    release()
    await list.getByRole('option').first().waitFor()
    assert.ok(await list.evaluate(el => el.scrollHeight > el.clientHeight))
    assert.deepEqual(await dialog.boundingBox(), bounds)
    const scopes = dialog.getByTestId('resume-scopes')
    const longTab = scopes.getByTitle(longBackend)
    await longTab.click()
    await list.getByText('Session 0', { exact: true }).waitFor()
    assert.equal(await list.getByRole('option').count(), 1)
    assert.deepEqual(await dialog.boundingBox(), bounds)
    await page.getByTestId('resume-current').click()
    await list.waitFor()
    await page.setViewportSize({ width: 360, height: 720 })
    const narrow = await dialog.boundingBox()
    assert.ok(await scopes.evaluate(el => el.scrollWidth > el.clientWidth))
    await page.getByTestId('resume-filter').press('Shift+Tab')
    await list.getByText('Session 0').waitFor()
    assert.equal(await longTab.getAttribute('aria-pressed'), 'true')
    assert.ok(await longTab.evaluate(el => {
      const bar = el.parentElement.getBoundingClientRect(), tab = el.getBoundingClientRect()
      return bar.left <= tab.left && tab.right <= bar.right && tab.width > 0
    }))
    const close = await dialog.locator('[data-close]').boundingBox()
    assert.ok(close.x + close.width <= narrow.width)
    assert.deepEqual(await dialog.boundingBox(), narrow)
    await page.setViewportSize({ width: 1280, height: 850 })
    await page.getByTestId('resume-archived').click()
    await page.getByTestId('resume-filter').fill('Alpha')
    await list.getByText('Alpha').waitFor()
    assert.equal(await list.getByRole('option').count(), 1, 'search hides Beta but clear still covers the full archive')
    assert.deepEqual(await dialog.boundingBox(), bounds)
    await page.getByTestId('resume-clear').click()
    await page.getByTestId('confirm-yes').click()
    await list.getByText(/No matching sessions|没有匹配的会话/).waitFor()
    assert.deepEqual(deleted, [{ archivedId: 'a' }, { archivedId: 'b', deleteAll: 'members' }])
    assert.deepEqual(await dialog.boundingBox(), bounds)
    assert.ok(await page.getByTestId('resume-clear').isDisabled())
    assert.deepEqual(errors, [])
  } finally {
    release()
    await context.close()
  }
})

test('two pages choose projects independently', async t => {
  // Same browser profile (shared localStorage), two pages on one daemon.
  const working = new Set()
  const { context, page: a, errors } = await site.open(undefined, { onSocket(ws) {
    ws.on('framereceived', ({ payload }) => {
      const frame = JSON.parse(payload)
      const meta = frame.event === 'session.patch' ? frame.data.meta : frame.result?.meta
      if (meta?.working?.active) working.add(meta.file)
    })
  } })
  t.after(() => context.close())
  await ensureProjects(a, 'proj')
  const b = await context.newPage()
  b.on('pageerror', (e) => errors.push(String(e)))
  // Pairings are always kept in the context: the new page connects too.
  await b.goto(site.base)
  await b.getByTestId('sidebar').waitFor({ timeout: 15000 })
  await waitLabel(b, 'proj')
  // Unpin proj: both uses must visibly reorder A's picker, not its selection.
  await a.getByTestId('project-button').click()
  const restorePin = await pinProject(a, false)
  const first = a.getByTestId('project-row').first()
  await first.getByText('proj', { exact: true }).waitFor({ timeout: 10000 })
  await chooseProject(b, 'alpha')
  await first.getByText('alpha', { exact: true }).waitFor({ timeout: 10000 })
  assert.equal((await label(a).innerText()).trim(), 'proj')
  await chooseProject(a, 'alpha')
  await a.getByTestId('project-button').click()
  await chooseProject(b, 'proj')
  await first.getByText('proj', { exact: true }).waitFor({ timeout: 10000 })
  assert.equal((await label(a).innerText()).trim(), 'alpha')
  assert.equal((await label(b).innerText()).trim(), 'proj')
  if (restorePin) await pinProject(a, true)
  await a.getByTestId('project-button').click()
  await a.getByTestId('project-list').waitFor({ state: 'hidden' })
  await shot(a, 'sidebar-two-pages-a')
  await shot(b, 'sidebar-two-pages-b')

  // Work started later on B joins A across projects. The completion dot
  // requires subscription updates, not just a row from sessions.live.
  await a.getByTestId('new-session').click()
  await b.getByTestId('new-session').click()
  const finish = await startStream(t, b)
  const file = await activeFileOf(b)
  const remote = activeRowOf(a, file)
  // The spinner also appears while opening, before the subscription starts.
  await waitBeforeDeadline(() => working.has(file), 10000, "A's working snapshot or patch")
  await remote.getByTestId('active-spinner').waitFor({ timeout: 10000 })
  finish()
  await doneMark(remote)
  await b.getByTestId('transcript').getByText('SLOW_DONE').waitFor({ timeout: 10000 })
  assert.equal(await a.getByTestId('new-session').getAttribute('data-active'), 'true')
  assert.equal((await label(a).innerText()).trim(), 'alpha')
  assert.deepEqual(errors, [])
})

test('dark theme and the phone drawer', async () => {
  const dark = await site.open({ width: 1440, height: 900 }, { colorScheme: 'dark' })
  await dark.page.getByTestId('sidebar').waitFor()
  await dark.page.getByTestId('history-row').first().waitFor({ timeout: 10000 })
  await shot(dark.page, 'sidebar-desktop-dark-recents')
  await dark.page.getByTestId('project-button').click()
  await dark.page.getByTestId('project-list').waitFor()
  await shot(dark.page, 'sidebar-desktop-dark')
  assert.deepEqual(dark.errors, [])
  await dark.context.close()

  const { context, page, errors } = await site.open({ width: 390, height: 844 })
  await openDrawer(page)
  await page.getByTestId('project-button').click()
  await page.getByTestId('project-list').waitFor()
  await shot(page, 'sidebar-mobile-drawer')
  // Switching projects keeps the drawer open; only the project list closes.
  const current = (await label(page).innerText()).trim()
  const other = current === 'alpha' ? 'proj' : 'alpha'
  for (const name of [other, current]) {
    await chooseProject(page, name)
    await page.getByTestId('project-list').waitFor({ state: 'detached' })
    await afterLayout(page)
    assert.equal(await page.locator('aside[aria-hidden="true"]').count(), 0, 'the drawer stays open after switching to ' + name)
    await page.getByTestId('new-session').waitFor()
  }
  // Choosing a session closes the drawer.
  await page.getByTestId('session-entry').first().click()
  await page.waitForFunction(() => document.querySelector('aside[aria-hidden="true"]'), null, { timeout: 5000 })
  await shot(page, 'sidebar-mobile-closed')
  assert.deepEqual(errors, [])
  await context.close()
})

// daemon.info.pluginFooter from quotaDisplay: weekly windows render as compact
// icon-above-percentage readouts, balances only appear in details.
const quotaFooter = () => ({
  title: 'QUOTA',
  meters: [
    { label: 'pi · Codex 7d', short: 'Cx', logo: 'hex-knot', percent: 62, resetAt: Date.now() + 2 * 86_400_000 + 5 * 3_600_000 },
    { label: 'agy · Claude 7d', short: 'Cl', logo: 'starburst', percent: 12, tone: 'warning', resetAt: Date.now() + 5 * 3_600_000 + 12 * 60_000 },
    { label: 'agy · Gemini Pro 7d', short: 'Ge', logo: 'four-spark', percent: 0, tone: 'danger' },
  ],
  details: [
    { label: 'pi · Codex 5h', value: '84%', resetAt: Date.now() + 3 * 3_600_000 + 20 * 60_000 },
    { label: 'pi · Credits', value: '82334' },
  ],
})

function todoCard() {
  const rows = ['Check layout', 'Test keyboard focus', 'Compare screenshots'].map((text, i) => ({
    key: 'task' + i, spans: [{ text }], checked: i === 0,
    action: { id: 'toggle' + i, label: i === 0 ? 'Mark incomplete' : 'Mark complete' },
    actions: [{ id: 'remove' + i, icon: 'delete', label: 'Delete task' }],
  }))
  return {
    id: 'todo.tasks', title: 'TODO',
    text: rows.map(r => (r.checked ? '✓ ' : '☐ ') + r.spans[0].text).concat('Progress: 33.33%').join('\n'),
    blocks: [{ kind: 'list', key: 'tasks', rows }, { kind: 'meter', label: 'Progress', percent: 100 / 3 }],
  }
}

async function usagePage(viewport, colorScheme, { sidebarWidth, quota = quotaFooter(), modules = false, beforeInfo, locale } = {}) {
  const errors = []
  const routeRPC = () => {
    let infoId = -1
    return {
      request(f) {
        if (['usage.plans', 'usage.unsubscribe', 'usage.setEnabled', 'usage.setSource', 'plugins.act'].includes(f.method)) {
          errors.push('unexpected RPC in read-only sidebar: ' + f.method)
        }
        if (f.method === 'daemon.info') {
          infoId = f.id
          return beforeInfo?.()
        }
      },
      response(f) {
        if (f.id === infoId && f.result) {
          f.result.pluginSidebar = [todoCard()]
          f.result.pluginWidgets = [{ id: 'todo.tasks', kind: 'sidebar', title: 'Todo' }]
          if (quota) {
            f.result.pluginWidgets.push({ id: 'quota', kind: 'meter', title: 'QUOTA' })
            f.result.pluginFooter = quota
          }
          if (modules) {
            f.result.pluginWidgets.push({ id: 'notes.build', kind: 'sidebar', title: 'Build' })
            f.result.pluginSidebar.push({ id: 'notes.build', title: 'Build', text: 'Ready', blocks: [{ kind: 'text', text: 'Ready' }] })
          }
          return f
        }
      },
    }
  }
  return site.open(viewport, { colorScheme, locale, hasTouch: viewport.width < 768, prefs: sidebarWidth && { sidebarWidth }, errors, routeRPC })
}

async function checkProjectAlignment(page) {
  const logo = page.getByTestId('project-button').locator('svg').first()
  const left = await page.getByTestId('recent-label').boundingBox()
  const right = await page.getByTestId('recent-fold').locator('svg').boundingBox()
  const plus = await page.getByTestId('new-session').locator('svg').boundingBox()
  // The logo sits on a lightly tinted tile and keeps the shared inset.
  assert.match(await logo.evaluate(el => getComputedStyle(el.parentElement).backgroundColor), /\/ 0\.1\)$|, 0\.1\)$/)
  assert.equal((await logo.boundingBox()).x, left.x)
  const sidebar = await page.getByTestId('sidebar').boundingBox()
  // Phones: an 8px outer margin and a 20px text inset; desktop keeps 4px and 16px.
  const phone = page.viewportSize().width < 768
  assert.equal(left.x - sidebar.x, phone ? 20 : 16, 'the shared sidebar content inset')
  assert.equal(plus.x, left.x)
  const search = await page.getByTestId('open-resume').locator('svg').boundingBox()
  assert.ok(Math.abs(right.x + right.width / 2 - search.x - search.width / 2) <= 1, 'Search aligns with section chevrons')
  await page.getByTestId('plugin-todo.tasks-label').waitFor({ timeout: 5000 })
  const footer = await page.getByTestId('sidebar').evaluate(side => {
    const box = selector => side.querySelector(selector).getBoundingClientRect()
    const dot = box('[data-testid="daemon-dot"]')
    const gear = box('[data-testid="open-settings"] svg')
    const bounds = side.getBoundingClientRect()
    const newSession = box('[data-testid="open-resume"] svg')
    const foot = side.querySelector('[data-testid="sidebar-footer"]')
    const style = getComputedStyle(foot)
    return {
      // The footer line shares the list inset on both layouts.
      top: box('[data-testid="daemon-button"]').top - foot.getBoundingClientRect().top - parseFloat(style.borderTopWidth) - parseFloat(style.paddingTop),
      line: foot.getBoundingClientRect().left - box('[data-testid="recent-heading"]').left,
      left: dot.left - box('[data-testid="plugin-todo.tasks-label"]').left,
      right: gear.x + gear.width / 2 - (newSession.x + newSession.width / 2),
      inset: (bounds.bottom - gear.bottom) - (bounds.right - gear.right),
    }
  })
  for (const [key, delta] of Object.entries(footer)) assert.ok(Math.abs(delta) <= 1, 'footer ' + key + ' offset: ' + delta)
  assert.equal(await page.getByTestId('sidebar-footer').evaluate(el => getComputedStyle(el).borderTopWidth), '1px', 'a line above the footer on both layouts')
  const name = await label(page).boundingBox()
  const path = await page.getByTestId('project-header-path').boundingBox()
  assert.equal(name.x, path.x)
}

test('Settings → Sidebar moves modules and the divider, keeping the layout on reload', async t => {
  let gate
  const { context, page, errors } = await usagePage({ width: 1280, height: 800 }, 'light', {
    sidebarWidth: 220, modules: true, beforeInfo: () => gate?.promise,
  })
  t.after(() => context.close())
  const list = page.getByTestId('sidebar-list')
  const panel = page.getByTestId('sidebar-order-panel')
  const row = id => panel.locator(`[data-sidebar-order="${id}"]`)
  const todo = 'sidebar:todo.tasks', build = 'sidebar:notes.build'
  const order = () => panel.getByRole('slider').evaluateAll(rows => rows.map(r => r.dataset.sidebarOrder))
  const layout = async () => {
    const [above, below, space] = await list.evaluate(el => {
      const bounds = el.getBoundingClientRect()
      const gap = el.querySelector('[data-testid="sidebar-spacer"]')
      const start = gap.previousElementSibling?.getBoundingClientRect().bottom ?? bounds.top
      const end = gap.nextElementSibling?.getBoundingClientRect().top ?? bounds.bottom
      return [start - bounds.top, bounds.bottom - end, end - start]
    })
    assert.ok(space > 4, 'the divider leaves space between the surrounding sections')
    return [above, below]
  }
  await page.getByTestId('session-entry').first().click()
  await page.getByTestId('active-heading').hover()
  assert.equal(await list.getByTestId('sidebar-order').count(), 0)
  await page.getByTestId('open-settings').click()
  await page.getByTestId('settings-tab-sidebar').click()
  assert.deepEqual(await order(), ['active', 'recent', 'divider', todo, build])
  await shot(page, 'settings-sidebar-order')
  const start = await row('active').boundingBox()
  await page.mouse.move(start.x + 32, start.y + 22)
  await page.mouse.down()
  await page.mouse.move(start.x + 32, start.y + 110, { steps: 8 })
  await page.keyboard.press('Escape')
  await page.mouse.up()
  assert.deepEqual(await order(), ['active', 'recent', 'divider', todo, build], 'Esc cancels only the drag')
  await row('divider').dragTo(row('active'))
  assert.equal((await layout())[0], 0, 'all sections sit at the bottom')
  await row('divider').dragTo(row(build))
  assert.equal((await layout())[1], 0, 'all sections sit at the top')
  await row(build).dragTo(row('active'))
  await row('divider').dragTo(row('recent'))
  assert.deepEqual(await order(), [build, 'active', 'divider', 'recent', todo])
  await row('recent').focus()
  await page.keyboard.press('ArrowUp')
  assert.deepEqual(await order(), [build, 'active', 'recent', 'divider', todo])
  await closeSettings(page)
  await page.getByTestId('plugin-todo.tasks-fold').click()
  await page.getByTestId('active-fold').click()
  const skeleton = page.getByTestId('app-skeleton')
  const placeholders = () => skeleton.locator('[data-sidebar-skeleton]').evaluateAll(elements => elements.map(el =>
    [el.dataset.sidebarSkeleton, el.querySelectorAll('[role="status"] > [aria-hidden="true"]').length]))
  gate = Promise.withResolvers()
  await page.reload()
  await skeleton.waitFor({ timeout: 5000 })
  assert.deepEqual(await placeholders(), [[build, 1], ['active', 0], ['recent', 6], ['divider', 0], [todo, 0]])
  await shot(page, 'sidebar-cached-layout')
  gate.resolve()
  await page.getByTestId('active-heading').waitFor({ timeout: 10000 })
  assert.equal(await page.getByTestId('active-fold').getAttribute('aria-expanded'), 'false')
  await list.getByTestId('plugin-sidebar-title').waitFor()
  assert.equal(await page.getByTestId('plugin-todo.tasks-fold').getAttribute('aria-expanded'), 'false')
  const positions = await list.evaluate(el => [...el.querySelectorAll('h2, [data-testid="sidebar-spacer"]')].map(n =>
    n.querySelector('[data-testid$="-label"]')?.textContent || n.innerText || 'gap'))
  assert.deepEqual(positions, ['BUILD', 'Active', 'Recent', 'gap', 'TODO'])
  // A hairline separates visible parts: none above the first, none for the
  // spacer, and the one after the spacer sits right on top of the next part.
  const lines = () => list.evaluate(el => [...el.children].filter(n => n.classList.contains('mg-sidebar-part'))
    .map(n => [n.querySelector('[data-testid$="-label"]')?.textContent || 'BUILD', getComputedStyle(n).borderTopWidth]))
  assert.deepEqual(await lines(), [['BUILD', '0px'], ['Active', '1px'], ['Recent', '1px'], ['TODO', '1px']])
  assert.ok((await layout()).every(space => space > 0))
  await page.getByTestId('recent-fold').click()
  await page.evaluate(() => localStorage.setItem('mogu.web.v1:pref:hiddenPluginSidebar', JSON.stringify(['notes.build'])))
  gate = Promise.withResolvers()
  await page.reload()
  await skeleton.waitFor({ timeout: 5000 })
  assert.deepEqual(await placeholders(), [['active', 0], ['recent', 0], ['divider', 0], [todo, 0]])
  gate.resolve()
  await list.getByTestId('plugin-todo.tasks-heading').waitFor()
  assert.equal(await list.getByTestId('plugin-sidebar-title').count(), 0)
  assert.equal(await list.getByTestId('recent-fold').getAttribute('aria-expanded'), 'false')
  assert.deepEqual(await lines(), [['Active', '0px'], ['Recent', '1px'], ['TODO', '1px']], 'a hidden part leaves no line')
  assert.deepEqual(errors, [])
})

test('sidebar widths: narrow, default and wide stay aligned', async () => {
  for (const [width, scheme] of [[220, 'light'], [288, 'dark'], [420, 'light']]) {
    const { context, page, errors } = await usagePage({ width: 1440, height: 900 }, scheme, { sidebarWidth: width })
    await page.getByTestId('sidebar').waitFor()
    await page.getByTestId('plugin-footer').waitFor({ timeout: 10000 })
    await page.getByTestId('history-row').first().waitFor({ timeout: 10000 })
    await page.waitForFunction((w) => Math.abs(document.querySelector('[data-testid="sidebar"]').getBoundingClientRect().width - w) <= 1.5, width, { timeout: 5000 })
    await noOverflow(page, width + 'px')
    await checkProjectAlignment(page)
    const nameWidth = await page.getByTestId('daemon-name').evaluate(el => el.getBoundingClientRect().width)
    assert.ok(nameWidth >= 16, width + 'px: daemon name squeezed to ' + nameWidth)
    assert.equal(await page.getByTestId('plugin-meter-more').count(), 0)
    assert.equal(await page.getByTestId('plugin-meter').count(), 3)
    const [project] = await textLeft(page, '[data-testid="project-name-label"]')
    const [recent] = await textLeft(page, '[data-testid="recent-heading"]')
    assert.ok(project > recent, 'space for the project icon')
    await shot(page, 'sidebar-width-' + width + '-' + scheme)
    assert.deepEqual(errors, [])
    await context.close()
  }
})

test('without a daemon quota snapshot sidebar cards do not trigger a plan subscription', async () => {
  const { context, page, errors } = await usagePage({ width: 1440, height: 900 }, 'light', { quota: null })
  await page.getByTestId('sidebar-footer').waitFor()
  await page.getByTestId('history-row').first().waitFor({ timeout: 10000 })
  await page.getByRole('checkbox', { name: /Check layout/, checked: true }).waitFor()
  await page.waitForTimeout(500)
  assert.equal(await page.getByTestId('plugin-footer').count(), 0)
  assert.deepEqual(errors, [])
  await context.close()
})

test('a balance-only quota has its own details entry without a quota bar', async t => {
  const quota = { title: 'QUOTA', meters: [], details: [{ label: 'Credits', value: '42' }] }
  const { context, page, errors } = await usagePage({ width: 1440, height: 900 }, 'light', { quota })
  t.after(() => context.close())
  const footer = page.getByTestId('plugin-footer')
  await footer.getByTestId('plugin-footer-details-entry').waitFor()
  assert.equal(await footer.getByTestId('plugin-meter').count(), 0)
  await checkSeparateQuota(page)
  await footer.getByRole('button', { name: 'QUOTA: Credits 42' }).click()
  const detail = page.getByRole('region', { name: 'Remaining quota' })
  assert.match(await detail.getByTestId('plugin-footer-detail-row').innerText(), /Credits[\s\S]*42/)
  await page.keyboard.press('Escape')
  await detail.waitFor({ state: 'detached', timeout: 3000 })
  assert.deepEqual(errors, [])
})

test('fewer than three quota sources render inline left-to-right in the sidebar footer', async t => {
  const quota = {
    title: 'QUOTA',
    meters: [
      { label: 'pi · Codex 7d', logo: 'hex-knot', percent: 62, resetAt: Date.now() + 2 * 86_400_000 },
      { label: 'agy · Claude 7d', logo: 'starburst', percent: 12, tone: 'warning', resetAt: Date.now() + 5 * 3_600_000 },
    ],
    details: [{ label: 'pi · Credits', value: '82334' }],
  }
  const { context, page, errors } = await usagePage({ width: 1440, height: 900 }, 'dark', { quota })
  t.after(() => context.close())
  const usage = page.getByTestId('plugin-footer')
  await usage.waitFor({ timeout: 10000 })
  const items = usage.getByTestId('plugin-meter')
  assert.equal(await items.count(), 2)
  const geometry = await items.evaluateAll((els) =>
    els.map((e) => {
      const logo = e.querySelector('[data-testid="plugin-meter-logo"]').getBoundingClientRect()
      const value = e.querySelector('[data-testid="plugin-meter-value"]').getBoundingClientRect()
      return {
        style: e.getAttribute('data-style'),
        besideLogo: value.left >= logo.right && Math.abs((logo.top + logo.height / 2) - (value.top + value.height / 2)) <= 2,
      }
    }),
  )
  assert.ok(geometry.every((g) => g.style === 'inline' && g.besideLogo), 'inline geometry: ' + JSON.stringify(geometry))
  await checkSeparateQuota(page)
  await clipShot(page, 'sidebar-usage-inline-dark-crop', 'sidebar-footer')
  assert.deepEqual(errors, [])
})

test('many quota sources fold overflow into +N and align percentage details with meters', async t => {
  const now = Date.now()
  const quota = {
    title: 'QUOTA',
    meters: [
      { label: 'pi · Codex', percent: 0, tone: 'danger', resetAt: now + (24 + 8) * 3_600_000 },
      { label: 'agy · Gemini Pro', percent: 14, tone: 'warning', resetAt: now + 2 * 3_600_000 },
      { label: 'agy · Gemini 7d', percent: 93, resetAt: now + (3 * 24 + 13) * 3_600_000 },
      { label: 'pool-4', percent: 73, resetAt: now + 5 * 86_400_000 },
      { label: 'pool-5', percent: 100, resetAt: now + 7 * 86_400_000 },
      { label: 'pool-6', percent: 68 },
      { label: 'pool-7', percent: 45 },
      { label: 'pool-8', percent: 84 },
      { label: 'pool-9', percent: 96 },
      { label: 'pool-10', percent: 32 },
      { label: 'pool-11', percent: 78 },
      { label: 'pool-12', percent: 55 },
      { label: 'pool-13', percent: 90 },
    ],
    details: [
      { label: 'codex · Codex 5h', value: '14%', tone: 'warning', resetAt: now + 2 * 3_600_000 },
      { label: 'pi · Codex credits', value: '36.5k' },
    ],
  }
  const { context, page, errors } = await usagePage({ width: 1440, height: 900 }, 'light', { quota })
  t.after(() => context.close())
  const usage = page.getByTestId('plugin-footer')
  await usage.waitFor({ timeout: 10000 })
  const items = usage.getByTestId('plugin-meter')
  assert.equal(await items.count(), 3)
  assert.equal(await usage.getByTestId('plugin-meter-more').innerText(), '+10')
  assert.equal(await items.first().getByTestId('plugin-meter-value').innerText(), '0%')
  await checkSeparateQuota(page)
  await clipShot(page, 'sidebar-usage-overflow-crop', 'sidebar-footer')
  await usage.getByRole('button', { name: /^QUOTA:/ }).click()
  const detail = page.getByRole('region', { name: 'Remaining quota' })
  await detail.waitFor({ timeout: 3000 })
  const metrics = await detail.evaluate((el) => {
    const meterRows = [...el.querySelectorAll('[data-testid="plugin-footer-meter-row"]')]
    const detailRows = [...el.querySelectorAll('[data-testid="plugin-footer-detail-row"]')]
    const tracks = [...el.querySelectorAll('.bg-meter-track')].map((t) => t.getBoundingClientRect())
    return {
      overflow: el.scrollWidth > el.clientWidth,
      scrollsVertically: el.scrollHeight > el.clientHeight,
      zeroHasFill: !!meterRows[0].querySelector('.bg-meter-track > span'),
      percentDetailHasBar: !!detailRows[0].querySelector('.bg-meter-track > span'),
      creditsDetailHasBar: !!detailRows[1].querySelector('.bg-meter-track'),
      trackCount: tracks.length,
      trackLefts: [...new Set(tracks.map((r) => Math.round(r.left)))],
      trackWidths: [...new Set(tracks.map((r) => Math.round(r.width)))],
      trackHeights: [...new Set(tracks.map((r) => Math.round(r.height)))],
    }
  })
  assert.equal(metrics.overflow, false, 'overflow popover stays inside viewport')
  assert.equal(metrics.scrollsVertically, true, 'overflow popover caps height and scrolls internally')
  assert.equal(metrics.zeroHasFill, false, '0% horizontal popover bar stays an empty track')
  assert.equal(metrics.percentDetailHasBar, true, 'percentage detail row renders bar')
  assert.equal(metrics.creditsDetailHasBar, false, 'non-percentage credits row renders without a bar')
  assert.equal(metrics.trackCount, 14, '13 meters + 1 percentage detail')
  assert.equal(metrics.trackLefts.length, 1, 'all horizontal bars align in one column')
  assert.equal(metrics.trackWidths.length, 1, 'all horizontal bars share one width')
  assert.deepEqual(metrics.trackHeights, [4], 'all progress bars are 4px tall')
  await shot(page, 'sidebar-usage-overflow-detail')
  assert.deepEqual(errors, [])
})

async function checkSeparateQuota(page) {
  const quota = page.getByTestId('plugin-footer')
  const info = await quota.evaluate(el => {
    const settings = el.parentElement.querySelector('[data-testid="open-settings"]')
    const daemon = el.parentElement.querySelector('[data-testid="daemon-button"]')
    return {
      parent: el.parentElement.dataset.testid,
      gap: settings.getBoundingClientRect().left - el.getBoundingClientRect().right,
      backgrounds: [daemon, el, el.querySelector('button'), settings].map(node => getComputedStyle(node).backgroundColor),
    }
  })
  assert.equal(info.parent, 'sidebar-footer')
  assert.ok(info.gap >= 6, 'separate quota and settings targets: ' + info.gap)
  assert.deepEqual(info.backgrounds, Array(4).fill('rgba(0, 0, 0, 0)'))
}

test('daemon quota gauges and structured detail popover on desktop and phone', async () => {
  for (const [scheme, locale] of [['light', 'zh-CN'], ['dark', 'en-US']]) {
    const { context, page, errors } = await usagePage({ width: 1440, height: 900 }, scheme, { locale })
    const usage = page.getByTestId('plugin-footer')
    await usage.waitFor({ timeout: 10000 })
    const trigger = usage.getByRole('button', { name: /^QUOTA:/ })
    const gauges = trigger.getByTestId('plugin-meter')
    assert.equal(await gauges.count(), 3)
    // Equally spaced icon-above-percentage items: ~16px neutral icons above ~12px percentages.
    const geometry = await gauges.evaluateAll((els) =>
      els.map((e) => {
        const box = e.getBoundingClientRect()
        const logo = e.querySelector('[data-testid="plugin-meter-logo"]')?.getBoundingClientRect()
        const value = e.querySelector('[data-testid="plugin-meter-value"]')
        const valueBox = value?.getBoundingClientRect()
        return {
          style: e.getAttribute('data-style'),
          width: Math.round(box.width),
          logoWidth: logo ? Math.round(logo.width) : 0,
          text: value?.textContent?.trim() ?? '',
          fontSize: value ? Math.round(parseFloat(getComputedStyle(value).fontSize)) : 0,
          belowLogo: !!(logo && valueBox && valueBox.top >= logo.bottom - 1),
        }
      }),
    )
    assert.ok(geometry.every((g) => g.style === 'gauge' && g.width >= 26 && g.logoWidth === 16 && g.fontSize === 12 && g.belowLogo), 'gauge geometry: ' + JSON.stringify(geometry))
    assert.deepEqual(geometry.map((g) => g.text), ['62%', '12%', '0%'])
    // The daemon is at the left of the footer, the gauges and settings at its right.
    const order = await page.getByTestId('sidebar-footer').evaluate((f) =>
      ['daemon-info', 'plugin-footer', 'open-settings'].map((id) => f.querySelector('[data-testid="' + id + '"]').getBoundingClientRect().left),
    )
    assert.ok(order[0] < order[1] && order[1] < order[2], 'footer order: ' + order)
    await checkSeparateQuota(page)
    await clipShot(page, 'sidebar-usage-bars-' + scheme + '-crop', 'sidebar-footer')
    assert.deepEqual(await gauges.evaluateAll((els) => els.map((e) => e.getAttribute('data-tone'))), ['ok', 'warning', 'danger'])
    // The gauges fit the sidebar on one row, aligned.
    const boxes = await gauges.evaluateAll((els) => els.map((e) => e.getBoundingClientRect()).map((r) => ({ top: Math.round(r.top), right: r.right })))
    const side = await page.getByTestId('sidebar').evaluate((e) => e.getBoundingClientRect().right)
    assert.equal(new Set(boxes.map((b) => b.top)).size, 1, 'one row')
    assert.ok(boxes.every((b) => b.right <= side), 'inside the sidebar')
    await page.getByTestId('session-entry').first().click()
    await page.getByTestId('active-entry').first().waitFor()
    await page.mouse.move(600, 250)
    const headings = page.getByTestId('sidebar-list').getByRole('heading')
    assert.equal(await headings.count(), 3)
    await shot(page, 'sidebar-usage-bars-' + scheme)
    const detail = page.getByRole('region', { name: locale === 'zh-CN' ? '剩余额度' : 'Remaining quota' })
    assert.equal(await trigger.getAttribute('aria-expanded'), 'false')
    await trigger.click()
    await detail.waitFor({ timeout: 3000 })
    await checkSeparateQuota(page)
    const text = await detail.innerText()
    assert.ok(text.includes(locale === 'zh-CN' ? '剩余额度' : 'Remaining quota'))
    assert.match(await detail.getByTestId('plugin-footer-detail-row').last().innerText(), /Credits[\s\S]*pi[\s\S]*82,334/)
    for (const s of ['Codex', '62%', 'Claude', '12%', 'Gemini Pro', '0%', '84%', '7d', '5h', 'pi', 'agy']) assert.ok(text.includes(s), 'detail lacks ' + s)
    assert.ok(!text.includes('Sonnet') && !text.includes('—'), 'unknown plans stay hidden')
    assert.match(text, locale === 'zh-CN' ? /2d [45]h 后重置/ : /Resets in 2d [45]h/)
    assert.match(text, locale === 'zh-CN' ? /[45]h \d+m 后重置/ : /Resets in [45]h \d+m/)
    // Structured ~45px 2-line rows: 4px bars align cleanly with brand logos on meters and matched 5h detail.
    const tableMetrics = await detail.evaluate((el) => {
      const tracks = [...el.querySelectorAll('.bg-meter-track')].map((t) => t.getBoundingClientRect())
      const logos = el.querySelectorAll('[data-testid="brand-icon"]').length
      const meterHeights = [...el.querySelectorAll('[data-testid="plugin-footer-meter-row"]')].map((r) => Math.round(r.getBoundingClientRect().height))
      return {
        overflow: el.scrollWidth > el.clientWidth,
        barLefts: [...new Set(tracks.map((r) => Math.round(r.left)))],
        barWidths: [...new Set(tracks.map((r) => Math.round(r.width)))],
        barHeights: [...new Set(tracks.map((r) => Math.round(r.height)))],
        meterHeights,
        logos,
      }
    })
    assert.equal(tableMetrics.overflow, false, 'popover fits without horizontal scroll')
    assert.equal(tableMetrics.barLefts.length, 1, 'bars align on one left edge: ' + JSON.stringify(tableMetrics))
    assert.equal(tableMetrics.barWidths.length, 1, 'bars share one width: ' + JSON.stringify(tableMetrics))
    assert.deepEqual(tableMetrics.barHeights, [4], '4px progress bars: ' + JSON.stringify(tableMetrics))
    assert.ok(tableMetrics.meterHeights.every((h) => h >= 43 && h <= 52), 'compact ~45px rows: ' + JSON.stringify(tableMetrics))
    assert.equal(tableMetrics.logos, 4, 'brand logos on 3 weekly meters + matched 5h detail')
    await shot(page, 'sidebar-usage-detail-' + scheme)
    await page.keyboard.press('Escape')
    await detail.waitFor({ state: 'detached', timeout: 3000 })
    await trigger.press('Enter')
    await detail.waitFor({ timeout: 3000 })
    assert.ok(await detail.evaluate(el => el === document.activeElement), 'keyboard opens the scrollable details')
    await page.keyboard.press('Escape')
    await detail.waitFor({ state: 'detached', timeout: 3000 })
    assert.ok(await trigger.evaluate(el => el === document.activeElement), 'focus returns to quota')
    assert.deepEqual(errors, [])
    await context.close()
  }

  // Phone: the drawer shows the equalizer bars; a tap opens the compact details table.
  const { context, page, errors } = await usagePage({ width: 390, height: 844 }, 'light')
  const cdp = await context.newCDPSession(page)
  await cdp.send('Emulation.setSafeAreaInsetsOverride', { insets: { top: 24, bottom: 30 } })
  await openDrawer(page, true)
  const usage = page.getByTestId('plugin-footer')
  await usage.waitFor({ timeout: 10000 })
  await page.getByTestId('session-entry').first().tap()
  await openDrawer(page, true)
  await page.getByTestId('active-entry').first().waitFor()
  for (const width of [430, 390, 320]) {
    await page.setViewportSize({ width, height: 844 })
    await noOverflow(page, width + 'px drawer')
    const drawer = await page.getByTestId('sidebar').boundingBox()
    assert.ok(Math.abs(drawer.width - Math.min(width * 0.8, 320)) < 1, 'drawer width at ' + width)
    const footer = await page.getByTestId('sidebar-footer').boundingBox()
    assert.equal(footer.y + footer.height, 844 - 30, 'footer above the bottom safe area at ' + width)
    await checkProjectAlignment(page)
    assert.equal(await page.getByTestId('plugin-todo.tasks-count').innerText(), '1/3')
    // RECENTS keeps the relative time on phones, right of the title and inside the row.
    const recentRow = page.getByTestId('history-row').first()
    const time = recentRow.getByTestId('history-time')
    assert.equal(await time.isVisible(), true)
    const [timeBox, titleBox, rowBox] = await Promise.all([time, recentRow.getByTestId('history-title'), recentRow].map(l => l.boundingBox()))
    assert.ok(titleBox.x + titleBox.width <= timeBox.x && timeBox.x + timeBox.width <= rowBox.x + rowBox.width, 'history time at ' + width)
    for (const id of ['history-more', 'plugin-task-more']) {
      assert.equal(await page.getByTestId(id).first().evaluate(e => getComputedStyle(e).opacity), '0')
    }
    assert.equal(await page.getByTestId('plugin-meter-more').count(), 0)
    const bars = usage.getByTestId('plugin-meter')
    assert.equal(await bars.count(), 3)
    const boxes = await page.getByTestId('sidebar-footer').evaluate(el =>
      [...el.querySelectorAll('[data-testid="daemon-button"], [data-testid="plugin-meter"], [data-testid="open-settings"]')]
        .map(node => node.getBoundingClientRect().toJSON()))
    assert.equal(boxes.length, 5)
    assert.ok(boxes.every((box, i) => box.width >= 4 && (i === 0 || box.left >= boxes[i - 1].right)))
    assert.ok(boxes.every(box => Math.abs(box.y + box.height / 2 - boxes[0].y - boxes[0].height / 2) < 1))
    await checkSeparateQuota(page)
    // A folded section sits midway between its line and the footer's line.
    await page.getByTestId('plugin-todo.tasks-fold').tap()
    await page.getByTestId('plugin-check').first().waitFor({ state: 'hidden' })
    const middle = await page.getByTestId('sidebar').evaluate(side => {
      const box = selector => side.querySelector(selector).getBoundingClientRect()
      const centre = r => r.top + r.height / 2
      const top = box('[data-testid="sidebar-checklists"]').top
      const bottom = box('[data-testid="sidebar-footer"]').top
      const recent = box('[data-testid="recent-heading"]').top
      return {
        mid: (top + bottom) / 2,
        parts: [box('[data-testid="plugin-todo.tasks-fold"]'), box('[data-testid="plugin-todo.tasks-label"]'), box('[data-testid="plugin-todo.tasks-count"]'), box('[data-testid="plugin-todo.tasks-fold"] svg')].map(centre),
        below: box('[data-testid="plugin-todo.tasks-fold"]').top - top,
        recentBelow: box('[data-testid="recent-fold"]').top - recent,
      }
    })
    for (const c of middle.parts) assert.ok(Math.abs(c - middle.mid) <= 1, `folded TODO off centre at ${width}: ${c} vs ${middle.mid}`)
    assert.ok(Math.abs(middle.below - middle.recentBelow) <= 1, 'every line has the same gap below it')
    await page.getByTestId('plugin-todo.tasks-fold').tap()
    await page.getByTestId('plugin-check').first().waitFor()
    await shot(page, 'sidebar-mobile-usage-' + width)
  }
  await page.getByTestId('open-settings').tap()
  await page.getByTestId('settings-tab-sidebar').tap()
  const panel = page.getByTestId('sidebar-order-panel')
  await panel.waitFor({ timeout: 3000 })
  await shot(page, 'settings-sidebar-phone')
  for (const direction of [-1, 1]) {
    const rect = await panel.locator('[data-sidebar-order="recent"]').getByTestId('sidebar-grip').boundingBox()
    const x = rect.x + rect.width - 16, y = rect.y + rect.height / 2
    const touch = (type, points) => cdp.send('Input.dispatchTouchEvent', { type, touchPoints: points })
    await touch('touchStart', [{ x, y }])
    await touch('touchMove', [{ x, y: y + direction * rect.height }])
    await touch('touchEnd', [])
    const first = direction === -1 ? 'recent' : 'active'
    assert.equal(await panel.getByRole('slider').first().getAttribute('data-sidebar-order'), first)
  }
  await page.keyboard.press('Escape')
  await panel.waitFor({ state: 'detached', timeout: 3000 })
  const recent = page.getByTestId('session-entry').first()
  await holdRow(page, recent, -36)
  assert.equal(await page.getByRole('menu').count(), 0, 'scrolling cancels long press')
  await holdRow(page, recent)
  await page.getByTestId('menu-rename').waitFor({ timeout: 3000 })
  assert.ok(await recent.isVisible(), 'long press does not open the session')
  await shot(page, 'sidebar-hold-recent')
  await page.keyboard.press('Escape')
  await usage.getByRole('button', { name: /^QUOTA:/ }).tap()
  const detail = page.getByRole('region', { name: 'Remaining quota' })
  await detail.waitFor({ timeout: 3000 })
  assert.match(await detail.getByTestId('plugin-footer-detail-row').last().innerText(), /Credits[\s\S]*pi[\s\S]*82,334/)
  const box = await detail.evaluate((e) => {
    const r = e.parentElement.getBoundingClientRect()
    return { ...r.toJSON(), overflow: e.scrollWidth > e.clientWidth }
  })
  assert.equal(box.overflow, false, 'phone popover fits without horizontal overflow')
  assert.ok(box.left >= 0 && box.right <= 320 && box.top >= 24 && box.bottom <= 844 - 30, 'the details fit the phone safe area')
  await shot(page, 'sidebar-mobile-usage-detail')
  await cdp.detach()
  assert.deepEqual(errors, [])
  await context.close()
})

/** Wait for the viewed row to have a saved file. */
async function activeFileOf(page) {
  const entry = page.locator(viewed + '[title$=".jsonl"]')
  await entry.waitFor({ timeout: 15000 })
  return entry.getAttribute('title')
}

const activeFiles = page => page.getByTestId('active').getByTestId('active-entry').evaluateAll(rows => rows.map(row => row.title))
const activeRowOf = (page, file) => page.getByTestId('active-row').filter({ has: page.locator(`[data-testid="active-entry"][title="${file}"]`) })
const recentRowOf = (page, file) => page.getByTestId('history-row').filter({ has: page.locator(`[data-testid="session-entry"][title="${file}"]`) })

async function newSavedSession(page, text) {
  await page.getByTestId('new-session').click()
  await sendSettled(page, text)
  return activeFileOf(page)
}

async function closeIdleRow(row) {
  await row.hover()
  await row.getByTestId('active-close').click()
  await row.waitFor({ state: 'detached' })
}

async function doneMark(row) {
  const mark = row.locator('[data-testid="state-dot"][data-dot="done"]')
  await mark.waitFor({ timeout: 15000 })
  assert.equal(await row.getByTestId('active-spinner').count(), 0)
  assert.equal(await mark.locator('svg').count(), 1, 'the done mark is a check icon')
  const title = await row.getByTestId('active-title').boundingBox()
  assert.ok((await mark.boundingBox()).x >= title.x + title.width, 'the check follows the title')
  return mark
}

// Measure the same narrow off-screen copy with and without a project prefix.
async function checkNarrowTitle(entry, expectedProject) {
  const layout = await entry.evaluate(row => {
    const copy = row.cloneNode(true)
    copy.style.cssText = 'position:absolute;left:-2000px;width:240px'
    row.parentElement.append(copy)
    const project = copy.querySelector('[data-testid="row-project"]')
    const name = project?.textContent.trim() ?? null
    const title = copy.querySelector('[data-testid="active-title"]')
    title.textContent = '一段很长的会话标题'.repeat(10)
    if (project) project.textContent = '数据分析'
    const truncated = title.scrollWidth > title.clientWidth && (!project || project.scrollWidth === project.clientWidth)
    if (project) project.textContent = project.textContent.repeat(30)
    const fits = copy.scrollWidth === copy.clientWidth && (!project || (project.scrollWidth > project.clientWidth && title.clientWidth > 50))
    copy.remove()
    return { name, truncated, fits, daemon: !!copy.querySelector('[data-testid="row-daemon"]') }
  })
  assert.deepEqual(layout, { name: expectedProject, truncated: true, fits: true, daemon: false })
}

// A hidden action must not pass the overlap check by leaving no boxes.
async function checkActiveRow(li, state) {
  const [project, close] = await li.evaluate(el => ['row-project', 'active-close'].map(id => {
    const node = el.querySelector(`[data-testid="${id}"]`)
    if (!node?.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true })) return null
    const { left, right, top, bottom, width, height } = node.getBoundingClientRect()
    return width && height ? { left, right, top, bottom } : null
  }))
  assert.ok(project, state + ': project name visible')
  assert.equal(!!close, state !== 'rest', state + ': close button visibility')
  if (close) assert.ok(project.right <= close.left + 0.5 || close.right <= project.left + 0.5 ||
    project.bottom <= close.top + 0.5 || close.bottom <= project.top + 0.5, state + ': project overlaps close button')
}

test("another project's session stays on ACTIVE with its project's name; × never meets it", async () => {
  const { context, page, errors } = await site.open()
  await ensureProjects(page, 'alpha')
  const file = await newSavedSession(page, 'elsewhere probe')
  await chooseProject(page, 'proj')
  const current = await newSavedSession(page, 'current project probe')
  const li = activeRowOf(page, file)
  await li.waitFor({ timeout: 10000 })
  await recentRowOf(page, current).waitFor({ timeout: 10000 })
  await afterLayout(page)
  assert.equal(await recentRowOf(page, file).count(), 0, 'other project not in RECENTS')
  assert.equal(await page.getByTestId('elsewhere').count(), 0)
  assert.equal(await page.getByTestId('history').getByTestId('row-project').count(), 0, 'RECENTS holds only this project')
  await checkNarrowTitle(li.getByTestId('active-entry'), 'alpha')
  const title = li.getByTestId('active-title')
  // This row may be clipped in a long ACTIVE list. Scroll deliberately *before*
  // taking the baseline. Locator.hover() otherwise scrolls it between samples,
  // which measures Playwright's scrolling instead of the actual pointer hover.
  await li.scrollIntoViewIfNeeded()
  const list = page.getByTestId('sidebar-list')
  const scroll = await list.evaluate(el => el.scrollTop)
  const before = await title.boundingBox()

  // At rest the project name shows and × does not.
  await page.mouse.move(900, 450)
  await checkActiveRow(li, 'rest')

  // Hover: × takes the row's end; the title stays put.
  await page.mouse.move(before.x + before.width / 2, before.y + before.height / 2)
  assert.equal(await list.evaluate(el => el.scrollTop), scroll, 'real pointer hover scrolled the sidebar')
  await checkActiveRow(li, 'hover')
  assert.deepEqual(await title.boundingBox(), before, 'the title does not move on hover')
  await shot(page, 'sidebar-elsewhere-hover')

  // Keyboard focus.
  await page.mouse.move(900, 450)
  await li.locator(':scope > button').focus()
  await checkActiveRow(li, 'focus')

  // Dark theme.
  await li.locator(':scope > button').blur()
  await page.emulateMedia({ colorScheme: 'dark' })
  await waitForPalette(page, 'dark')
  await li.hover()
  await checkActiveRow(li, 'dark hover')
  await shot(page, 'sidebar-elsewhere-hover-dark')

  // Phone: × always shows and stays clear of the name.
  await page.emulateMedia({ colorScheme: 'light' })
  await page.setViewportSize({ width: 390, height: 844 })
  await openDrawer(page)
  await checkActiveRow(li, 'phone')
  await shot(page, 'sidebar-elsewhere-phone')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, 'sidebar-elsewhere-phone-dark')

  assert.deepEqual(errors, [])
  await context.close()
})

test('ACTIVE restores recent activity first and remembers closing an idle session', async () => {
  const { context, page, errors } = await site.open()
  await ensureProjects(page, 'proj')
  const files = []
  for (const name of ['oldest', 'middle', 'latest']) files.push(await newSavedSession(page, 'active cache ' + name))
  assert.equal(new Set(files).size, 3)
  const [oldest, middle, latest] = files
  // Selecting an older session must not change activity order.
  await activeRowOf(page, oldest).getByTestId('active-entry').click()
  assert.equal(await activeFileOf(page), oldest)
  const restored = async expected => {
    await page.reload()
    for (const file of expected) await activeRowOf(page, file).waitFor()
    const order = await activeFiles(page)
    assert.deepEqual(order.filter(file => files.includes(file)), expected)
  }
  await restored([latest, middle, oldest])
  await closeIdleRow(activeRowOf(page, middle))
  await restored([latest, oldest])
  assert.equal(await activeRowOf(page, middle).count(), 0)
  assert.deepEqual(errors, [])
  await context.close()
})

async function checkSessionSpace(page) {
  const measure = () => page.getByTestId('sidebar-list').evaluate(list => {
    const get = id => list.querySelector(`[data-testid="${id}"]`)
    const active = get('active'), recent = get('recent-list')
    active.scrollTop = active.scrollHeight
    return {
      active: active.clientHeight, total: active.scrollHeight,
      end: active.lastElementChild.getBoundingClientRect().bottom - active.getBoundingClientRect().bottom,
      recent: recent.clientHeight, history: recent.scrollHeight,
      row: get('history-row').getBoundingClientRect().height, activeRow: get('active-entry').clientHeight,
      heading: Math.min(get('active-heading').clientHeight, get('recent-heading').clientHeight),
      outer: list.scrollHeight - list.clientHeight,
    }
  })
  for (const [width, height] of [[1440, 768], [390, 844]]) {
    await page.setViewportSize({ width, height })
    if (width === 390) await openDrawer(page)
    await page.getByTestId('history-row').first().waitFor()
    const regular = await measure()
    await page.setViewportSize({ width, height: 520 })
    const short = await measure()
    await page.getByTestId('recent-fold').click()
    const folded = await page.getByTestId('active').evaluate(el => el.clientHeight)
    await page.getByTestId('recent-fold').click()

    assert.equal(regular.active, regular.total, 'Active fits before Recent expands')
    assert.ok(short.active < short.total, 'excess Active rows scroll')
    assert.equal(short.recent, short.row, 'reserve one Recent row')
    assert.equal(folded, Math.min(short.total, short.active + short.recent), 'Active reclaims folded Recent rows')
    for (const size of [regular, short]) {
      assert.equal(size.activeRow, size.row)
      assert.equal(size.row, width === 390 ? 40 : 32, 'session row height')
      assert.ok(size.heading >= size.row && size.outer === 0, 'both headings and lists fit')
      assert.ok(Math.abs(size.end) < 1, 'the last Active row is reachable')
      assert.ok(size.recent >= size.row && size.recent < size.history, 'Recent is visible and scrollable')
    }
  }
}

test('RECENTS previews five rows and keeps expanded rows on resize; ACTIVE restores the selection and tracks work', async t => {
  const { context, page, errors } = await site.open()
  t.after(() => context.close())
  await ensureProjects(page, 'proj')
  // Enough sessions for more than ten rows; each one joins ACTIVE with its first send.
  const files = []
  const initial = await page.getByTestId('active-row').count()
  for (let i = 1; i <= 11; i++) {
    await page.getByTestId('new-session').click()
    await send(page, 'RECENT_' + i)
    files.push(await activeFileOf(page))
  }
  assert.equal(new Set(files).size, 11, 'each new session joins ACTIVE once')
  assert.equal(await page.getByTestId('active-row').count(), initial + 11)
  const recentCount = () => page.getByTestId('history-row').count()
  const more = page.getByTestId('recent-load-more')
  await more.waitFor({ timeout: 15000 })
  assert.equal(await recentCount(), 5)
  await more.click()
  await waitBeforeDeadline(async () => (await recentCount()) >= files.length, 15000, 'all eleven new sessions appear on the first page')
  await page.setViewportSize({ width: 1440, height: 560 })
  await afterLayout(page)
  assert.ok((await recentCount()) >= files.length, 'short windows scroll rather than truncate history')
  const recent = page.getByTestId('recent-list')
  const fixed = () => page.getByTestId('sidebar').evaluate(sidebar =>
    [...sidebar.querySelectorAll('[data-testid="active"], h2, [data-testid="sidebar-checklists"], footer')]
      .map(el => [el.getBoundingClientRect().top, el.scrollTop]))
  const positions = await fixed()
  const scrollRange = await recent.evaluate(el => Math.max(1600, el.scrollHeight - el.clientHeight + 200))
  await recent.hover()
  await page.mouse.wheel(0, scrollRange)
  await waitBeforeDeadline(() => recent.evaluate(el => el.scrollTop > 0 && el.scrollHeight - el.clientHeight - el.scrollTop < 1), 3000, 'recent sessions scroll to the end')
  // Deliver the boundary wheel before reversing; otherwise Chromium can
  // coalesce both wheel deltas into one downward scroll.
  await page.mouse.wheel(0, 600)
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
  assert.deepEqual(await fixed(), positions, 'overscrolling Recent stays inside the list')
  await page.mouse.wheel(0, -60)
  await waitBeforeDeadline(() => recent.evaluate(el => el.scrollHeight - el.clientHeight - el.scrollTop > 1), 3000, 'recent sessions scroll back')
  assert.deepEqual(await fixed(), positions, 'scrolling Recent does not move the rest of the sidebar')
  await shot(page, 'sidebar-short-window')
  await checkSessionSpace(page)
  await page.setViewportSize({ width: 1440, height: 900 })

  // Only the current chat reopens; the other idle rows return as summaries.
  await page.reload()
  assert.equal(await activeFileOf(page), files.at(-1))
  for (const file of files) await activeRowOf(page, file).waitFor()
  const restored = await activeFiles(page)
  assert.deepEqual(restored.filter(file => files.includes(file)).sort(), [...files].sort())
  const view = async (file) => {
    await recentRowOf(page, file).getByTestId('session-entry').click()
    await activeRowOf(page, file).locator(viewed).waitFor({ timeout: 10000 })
  }
  const [s9, s10, s11] = files.slice(8)

  // Open a saved session in another project, independent of earlier tests.
  await chooseProject(page, 'alpha')
  const other = await newSavedSession(page, 'other project')
  await closeIdleRow(activeRowOf(page, other))
  await view(other)
  await chooseProject(page, 'proj')
  // Idle: no mark at all.
  await view(s11)
  assert.equal(await activeRowOf(page, s11).getByTestId('state-dot').count(), 0, 'an idle session has no dot')
  // Done while you look elsewhere: a green check until it is viewed.
  await view(s10)
  const finishOther = await startStream(t, page)
  // Working: the title stays still and the ring spins on the right until hover.
  await view(s9)
  const finishCurrent = await startStream(t, page)
  const running = activeRowOf(page, s9)
  const spinner = running.getByTestId('active-spinner')
  await spinner.waitFor({ timeout: 10000 })
  assert.equal(await running.locator('.mg-sweep').count(), 0)
  assert.equal(await spinner.evaluate((e) => getComputedStyle(e).animationName), 'spin')
  const titleBox = await running.getByTestId('active-title').boundingBox()
  const ring = await spinner.boundingBox()
  assert.ok(ring.x >= titleBox.x + titleBox.width, 'spinner should follow the title')
  await running.hover()
  await spinner.waitFor({ state: 'hidden', timeout: 2000 })
  // Playwright may scroll the row into view on hover.
  const hoveredTitle = await running.getByTestId('active-title').boundingBox()
  assert.equal(hoveredTitle.x, titleBox.x, 'hover moved the title horizontally')
  assert.equal(hoveredTitle.width, titleBox.width, 'hover resized the title')
  await activeRowOf(page, s11).hover()
  await spinner.waitFor({ timeout: 2000 })
  assert.equal(await activeRowOf(page, s11).getByTestId('active-spinner').count(), 0)
  assert.equal(await running.getByTestId('state-dot').count(), 0, 'a running session has no dot')
  finishOther()
  await doneMark(activeRowOf(page, s10))
  await spinner.waitFor({ timeout: 2000 })
  await activeRowOf(page, s11).hover()
  await activeRowOf(page, s11).getByTestId('active-close').waitFor()
  await shot(page, 'sidebar-active-states-light')
  await page.emulateMedia({ colorScheme: 'dark' })
  await activeRowOf(page, s11).hover()
  await shot(page, 'sidebar-active-states-dark')
  assert.equal(await page.getByTestId('history').getByTestId('state-dot').count(), 0, 'no dots in RECENTS')
  assert.ok(await page.getByTestId('active').getByTestId('row-project').filter({ hasText: /^alpha$/ }).count())

  finishCurrent()
  await page.getByTestId('transcript').getByText('SLOW_DONE').waitFor({ timeout: 10000 })
  await page.getByTestId('stop').waitFor({ state: 'detached', timeout: 15000 })
  // Closing during a new run selects the neighbor without stopping the work.
  const finishLast = await startStream(t, page)
  await running.hover()
  await spinner.waitFor({ state: 'hidden', timeout: 2000 })
  const order = await activeFiles(page)
  const i = order.indexOf(s9)
  assert.notEqual(i, -1, 'running session is on the active list')
  const next = order[i + 1] ?? order[i - 1]
  await running.getByTestId('active-close').click()
  await running.waitFor({ state: 'detached', timeout: 5000 })
  assert.equal(await page.getByRole('dialog').count(), 0)
  assert.equal(await recentRowOf(page, s9).locator('.mg-sweep').count(), 1, 'the task still runs')
  assert.equal(await page.getByTestId('new-session').getAttribute('data-active'), 'false')
  assert.equal(await activeRowOf(page, next).getByTestId('active-entry').getAttribute('data-active'), 'true', 'the neighboring session is viewed')
  finishLast()

  // Phone: × always shows.
  await page.emulateMedia({ colorScheme: 'light' })
  await page.setViewportSize({ width: 390, height: 844 })
  await openDrawer(page)
  assert.ok(await activeRowOf(page, s11).getByTestId('active-close').isVisible(), '× always shown on phones')
  await shot(page, 'sidebar-active-phone-light')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, 'sidebar-active-phone-dark')

  // The preceding turn also said SLOW_DONE; reopening must show both replies.
  await recentRowOf(page, s9).getByTestId('session-entry').click()
  await page.getByTestId('transcript').getByText('SLOW_DONE').nth(1).waitFor({ timeout: 10000 })
  assert.deepEqual(errors, [])
})

test('legacy placement settings leave transcript scrolling and composer layout intact', async () => {
  const { context, page, errors } = await site.open(undefined, {
    prefs: { todosPosition: 'topRight' },
    routeRPC: () => ({
      response(frame) {
        const meta = frame.result?.meta ?? frame.data?.meta
        if (meta?.working) meta.working.turn = 12
        return frame
      },
    }),
  })
  const transcript = page.getByTestId('transcript')
  const input = page.getByTestId('composer-input')
  const checkBottom = async () => {
    assert.equal(await page.getByTestId('todo').count(), 0)
    assert.ok(await input.isVisible())
    const box = await input.boundingBox()
    assert.ok(box.y >= 0 && box.y + box.height <= page.viewportSize().height)
  }
  const metrics = () => page.evaluate(() => {
    const el = id => document.querySelector('[data-testid="' + id + '"]')
    const box = id => el(id).getBoundingClientRect()
    const scroller = el('transcript')
    return {
      top: scroller.scrollTop,
      gap: scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight,
      input: box('composer-input').top, edge: box('transcript').bottom,
      working: box('working').top,
      columns: ['transcript-column', 'composer-column'].map(id => [box(id).left, box(id).right]),
    }
  })
  try {
    await checkBottom()
    await sendSettled(page, Array.from({ length: 100 }, (_, i) => 'Transcript line ' + i).join('\n'))
    await page.getByTestId('working').getByText('12 turns', { exact: true }).waitFor({ timeout: 10000 })
    await waitBeforeDeadline(async () => (await metrics()).gap < 2, 5000, 'following the reply')
    const before = await metrics()
    assert.ok(before.top > 100 && before.gap < 2, JSON.stringify(before))
    assert.ok(Math.abs(before.working - before.edge) <= 0.5, 'working line follows the transcript directly')
    assert.deepEqual(before.columns[0], before.columns[1], 'transcript and composer align')
    await transcript.hover()
    await page.mouse.wheel(0, -450)
    // The wheel intent shows Latest before Chromium applies the scroll.
    await waitBeforeDeadline(async () => (await metrics()).gap >= 449, 5000, 'the reader moved up')
    await page.getByTestId('latest').waitFor({ timeout: 5000 })
    const reading = await metrics()
    assert.equal(reading.input, before.input)
    assert.equal(reading.working, before.working)
    await page.getByTestId('open-settings').click()
    await page.getByTestId('setting-width').waitFor()
    assert.equal(await page.getByTestId('setting-todos').count(), 0)
    await closeSettings(page)
    assert.equal((await metrics()).top, reading.top)
    await page.getByTestId('latest').click()
    await waitBeforeDeadline(async () => (await metrics()).gap < 2, 5000, 'back at the bottom')
    await page.getByTestId('hide-sidebar').click()
    await checkBottom()
    await page.getByTestId('show-sidebar').click()
    await checkBottom()
    for (const size of [{ width: 1100, height: 330 }, { width: 390, height: 844 }]) {
      await page.setViewportSize(size)
      await checkBottom()
      assert.equal(await page.evaluate(() => localStorage.getItem('mogu.web.v1:pref:todosPosition')), '"topRight"')
      await page.setViewportSize({ width: 1440, height: 900 })
      await checkBottom()
    }
    assert.deepEqual(errors, [])
  } finally {
    await context.close()
  }
})

test('phone: working metrics fit a 320px composer and disappear after stopping', async t => {
  const { context, page, errors } = await site.open({ width: 390, height: 844 })
  t.after(() => context.close())
  await sendSettled(page, 'phone metrics')
  assert.ok(await page.getByTestId('model-button').isVisible())
  await page.setViewportSize({ width: 320, height: 640 })
  await startStream(t, page)
  await page.getByTestId('header-ctx').waitFor({ timeout: 5000 })
  await page.getByTestId('task-stats').waitFor({ timeout: 5000 })
  const metrics = page.getByTestId('task-metrics')
  const box = await metrics.boundingBox()
  const column = await page.getByTestId('composer-column').boundingBox()
  assert.ok(box.width > 0 && box.x >= column.x && box.x + box.width <= column.x + column.width)
  assert.ok(box.x + box.width <= 320 && box.y + box.height <= column.y)
  assert.match(await page.getByTestId('task-stats').innerText(), /turn|轮/)
  await shot(page, 'phone-metrics-320')
  await page.getByTestId('task-time').click()
  assert.equal(await page.getByTestId('run-details').count(), 0)
  await page.getByTestId('stop').click()
  await metrics.waitFor({ state: 'detached', timeout: 5000 })
  assert.deepEqual(errors, [])
})
