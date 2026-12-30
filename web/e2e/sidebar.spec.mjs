// Sidebar: projects (set up, add with path completion, pin, switch), RECENTS
// (history threads with rename/delete and paging), in-progress and idle sessions
// across projects, with status marks and history actions,
// the working sweep, plan usage rings,
// two pages choosing projects independently, and the phone drawer.
// Run: scripts/e2e.sh e2e/sidebar.spec.mjs
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { randomBytes } from 'node:crypto'
import { mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { hostname } from 'node:os'
import { join } from 'node:path'
import { afterLayout, browserFixture, closeSettings, env, holdRow, poll, send, sendSettled, shot, sidebarAction, startDraft, waitBeforeDeadline, waitForPalette } from './helpers.mjs'

const sandbox = process.env.MOGU_E2E ?? ''
const projDir = join(sandbox, 'proj')
const alphaDir = join(projDir, 'alpha')

const site = browserFixture(() => {
  assert.ok(sandbox && sandbox === process.env.MOGU_TEST_DIR, 'run through scripts/e2e.sh')
  mkdirSync(alphaDir, { recursive: true })
})

const viewed = '[data-testid="active-entry"][data-active="true"]'
const selectedProject = page => page.getByTestId('project-button').getAttribute('data-project')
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
  const files = await page.getByTestId('sidebar-list').locator('.mg-sidebar-entry').evaluateAll((els) => els.map((e) => e.getAttribute('title') ?? '').filter((t) => t.endsWith('.jsonl')))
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
  await page.waitForFunction((n) => document.querySelector('[data-testid="project-button"]')?.dataset.project === n, name, { timeout: 10000 })
}

async function openProjects(page) {
  const top = () => page.getByTestId('sidebar-list').evaluate(el => el.getBoundingClientRect().top)
  const before = await top()
  // On phones /project opens the drawer; close it to reach the composer first.
  if (await page.locator('aside[aria-hidden="false"]').count()) {
    await page.keyboard.press('Escape')
    await page.getByTestId('show-sidebar').waitFor()
  }
  await send(page, '/project')
  await page.getByTestId('project-list').waitFor()
  assert.equal(await page.getByTestId('group-status').count(), 0)
  assert.equal(await page.getByTestId('group-project').count(), 0)
  assert.equal(await top(), before, 'opening the project list pushed the sidebar down')
}

async function chooseProject(page, name) {
  if (!(await page.getByTestId('project-list').isVisible())) await openProjects(page)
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
  assert.ok(await page.getByTestId('project-list').evaluate(el => el === document.activeElement), 'pinning returns focus to the list')
  return true
}

async function checkProjectRow(page) {
  const [daemon, collapse, search, add, picker] = await Promise.all(
    ['daemon-button', 'hide-sidebar', 'open-resume', 'new-session', 'project-button']
      .map(id => page.getByTestId(id).boundingBox()))
  const middle = r => r.y + r.height / 2
  assert.ok([daemon, collapse].every(r => Math.abs(middle(r) - middle(search)) <= 1))
  assert.ok(daemon.x + daemon.width <= search.x && search.x + search.width <= collapse.x)
  assert.ok(add.y >= search.y + search.height)
  assert.ok(add.width >= daemon.width + search.width)
  assert.ok(picker.y >= add.y + add.height && picker.x > add.x + add.width / 2)
}

async function checkGroupMenu(page, current) {
  await page.getByTestId('project-button').click()
  const menu = page.getByTestId('group-menu')
  await menu.waitFor()
  assert.equal(await page.getByTestId('project-list').count(), 0)
  assert.deepEqual(await menu.locator('button').evaluateAll(buttons => buttons.map(b => b.dataset.testid)), ['group-status', 'group-project'])
  const selected = menu.locator('button[aria-pressed="true"]')
  assert.equal(await selected.getAttribute('data-testid'), 'group-' + current)
  assert.equal(await menu.locator('svg').count(), 1)
  assert.equal(await selected.locator('svg path[d="M5 12l5 5L20 7"]').count(), 1)
  const status = await menu.getByTestId('group-status').boundingBox()
  const project = await menu.getByTestId('group-project').boundingBox()
  assert.ok(status.x === project.x && status.y + status.height <= project.y)
  const box = await menu.boundingBox()
  const side = await page.getByTestId('sidebar').boundingBox()
  assert.ok(box.x >= side.x && box.x + box.width <= side.x + side.width)
  assert.ok(box.y >= side.y && box.y + box.height <= side.y + side.height)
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
  await checkProjectRow(page)
  await checkGroupMenu(page, 'status')
  await page.getByTestId('group-project').click()
  await page.getByTestId('group-menu').waitFor({ state: 'hidden' })
  await page.getByTestId('projects-heading').waitFor()
  if (!(await page.getByTestId('project-toggle').and(page.getByTitle(alphaDir, { exact: true })).count())) {
    await page.getByTestId('projects-label').hover()
    await page.getByTestId('projects-add').click()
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
  }
  await checkGroupMenu(page, 'project')
  await page.getByTestId('group-status').click()
  await page.getByTestId('group-menu').waitFor({ state: 'hidden' })
  if (select) await chooseProject(page, select)
}

test('projects, Idle threads and the working sweep', async t => {
  const { context, page, errors } = await site.open()
  t.after(() => context.close())
  await ensureProjects(page)

  // Pin "proj": pinned projects come first.
  await openProjects(page)
  await pinProject(page, true)
  assert.equal(await page.getByTestId('project-row').first().getByTitle(projDir, { exact: true }).count(), 1, 'pinned project not first')
  await chooseProject(page, 'proj')

  // A conversation and a fork (threaded RECENTS row).
  const viewedFile = await newSavedSession(page, 'hi sidebar')
  await checkNarrowTitle(page.locator(viewed), 'proj')

  // The viewed session appears once in Idle and keeps its highlight.
  const sidebar = page.getByTestId('sidebar')
  assert.equal(await sidebar.locator('h2').filter({ hasText: /^(Open|已打开)$/ }).count(), 0)
  await page.locator(viewed).waitFor({ timeout: 10000 })
  assert.equal(await page.locator(viewed).count(), 1)
  const mine = activeRowOf(page, viewedFile)
  await mine.waitFor({ timeout: 10000 })
  assert.equal(await page.getByTestId('history').locator('[aria-current="page"]').count(), 1)
  assert.equal(await recentRowOf(page, viewedFile).count(), 0, 'no duplicate saved session')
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
  assert.equal(await child.getAttribute('data-depth'), null)
  await shot(page, 'sidebar-desktop-fork')

  // The left edge belongs to the brand. Idle rows reserve no status space.
  const roots = page.locator('[data-testid="history"] li')
  const [recentLeft] = await textLeft(page, '[data-testid="recent-label"]')
  const [activeLeft] = await textLeft(page, '[data-testid="active-label"]')
  assert.equal(activeLeft, recentLeft)
  const positions = await roots.getByTestId('session-brand').evaluateAll(icons => icons.map(icon => icon.getBoundingClientRect().left))
  assert.ok(positions.length > 0 && positions.every(x => x === recentLeft))
  assert.equal(await roots.getByTestId('row-status').count(), 0)
  const column = await textLeft(page, '[data-testid="history"] li :is([data-testid="active-title"], [data-testid="history-title"])')
  assert.ok(column[0] > positions[0], 'root title offset past brand icon')
  for (const left of column) assert.equal(left, column[0], 'root titles share one column')
  // Ordinary forks align with the source.
  const [parentLeft] = await textLeft(mine, '[data-testid="active-title"]')
  const [childLeft] = await textLeft(child, '[data-testid="history-title"]')
  assert.equal(childLeft, parentLeft, 'fork and source titles share one column')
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
  // The daemon is named at the top left; its details never show the token.
  assert.equal((await page.getByTestId('daemon-name').innerText()).trim(), hostname())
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

  // A running session sweeps its title (normal → dim band) in progress.
  await startStream(t, page)
  const working = page.locator('[data-testid="active-entry"][data-state="working"] .mg-sweep')
  await working.first().waitFor({ timeout: 10000 })
  await shot(page, 'sidebar-desktop-working')
  await page.getByTestId('stop').click()

  // Choosing a project targets the next draft without filtering the session list.
  await chooseProject(page, 'alpha')
  await mine.getByTestId('row-project').waitFor({ timeout: 10000 })
  assert.equal(await mine.getByTestId('row-project').innerText(), 'proj')
  await chooseProject(page, 'proj')
  assert.equal(await mine.getByTestId('row-project').innerText(), 'proj')

  // The resume dialog includes the saved session.
  const title = (await mine.getByTestId('active-title').innerText()).trim()
  await page.getByTestId('open-resume').click()
  await page.getByTestId('resume-filter').fill(title.slice(0, 12))
  await page.getByRole('option').filter({ hasText: title }).first().waitFor()
  await page.getByTestId('resume-filter').fill('zz-no-such-session')
  await page.getByText(/No matching sessions|没有匹配的会话/).waitFor()
  await shot(page, 'sidebar-desktop-resume')
  await page.keyboard.press('Escape')

  // In progress precedes Idle. New session is not a row.
  const left = (await page.locator(viewed).getAttribute('title')) ?? ''
  const order = await page.evaluate(() => document.querySelector('[data-testid="active-heading"]').compareDocumentPosition(document.querySelector('[data-testid="recent-heading"]')) & Node.DOCUMENT_POSITION_FOLLOWING)
  assert.ok(order, 'In progress sits above Idle')
  assert.match(await page.getByTestId('active-label').innerText(), /^(In progress|进行中)$/)
  assert.match(await page.getByTestId('recent-label').innerText(), /^(Idle|空闲)$/)
  assert.equal(await page.getByTestId('active-count').count(), 0)
  assert.equal(await page.getByTestId('recent-count').count(), 0)
  // The viewed row: a quiet background; its title keeps the normal weight.
  const viewedTitle = await page.locator('[data-testid="active-row"]:has([data-active="true"]) [data-testid="active-title"]').evaluate((e) => getComputedStyle(e).fontWeight)
  assert.ok(Number(viewedTitle) <= 500, 'the viewed title is bold: ' + viewedTitle)
  await checkProjectRow(page)
  await page.mouse.move(700, 450)
  const idleBg = await page.getByTestId('new-session').evaluate((el) => getComputedStyle(el).backgroundColor)
  assert.equal(idleBg, 'rgba(0, 0, 0, 0)')
  assert.ok(await page.getByTestId('new-session').evaluate(el =>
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
  const leftActive = activeRowOf(page, left)
  await leftActive.waitFor({ timeout: 5000 })
  await assertListedOnce(page)
  // The New session keeps its text while another session is viewed.
  await page.getByTestId('composer-input').fill('NEW_SESSION_TEXT')
  await leftActive.getByTestId('active-entry').click()
  await waitBeforeDeadline(async () => (await page.getByTestId('composer-input').inputValue()) !== 'NEW_SESSION_TEXT', 5000, 'the session is viewed')
  const orderBefore = await activeFiles(page)
  assert.equal(new Set(orderBefore).size, orderBefore.length, 'listed once: ' + orderBefore)
  // The trailing spinner becomes a check until the session is viewed.
  const finish = await startStream(t, page)
  await page.getByTestId('new-session').click()
  assert.equal(await page.getByTestId('composer-input').inputValue(), 'NEW_SESSION_TEXT')
  assert.deepEqual(await activeFiles(page), [left, ...orderBefore.filter(file => file !== left)])
  await leftActive.getByTestId('active-spinner').waitFor({ timeout: 5000 })
  const recentSweep = leftActive.locator('.mg-sweep')
  assert.equal(await recentSweep.evaluate((e) => getComputedStyle(e).color), 'rgba(0, 0, 0, 0)', 'the sweep is hidden by a text color')
  assert.equal(await recentSweep.evaluate((e) => e.getAnimations()[0].startTime), 0, 'the sweeps are out of phase')
  assert.equal(await page.getByTestId('sidebar').getByTestId('state-dot').count(), 0, 'no dot while it runs')
  assert.equal(await leftActive.locator('.mg-sweep').count(), 1, 'one working title')
  await shot(page, 'sidebar-desktop-running-dot')
  finish()
  const done = await doneMark(leftActive)
  await shot(page, 'sidebar-desktop-unread')
  assert.equal(await page.getByTestId('history').getByTestId('state-dot').count(), 1, 'completed session is in Idle')
  await leftActive.getByTestId('active-entry').click()
  await done.waitFor({ state: 'detached', timeout: 5000 })
  await page.getByTestId('transcript').getByText('SLOW_DONE').waitFor({ timeout: 10000 })
  // The only hover action is the saved session's menu. New leaves it in history.
  await leftActive.hover()
  await leftActive.getByTestId('history-more').waitFor()
  assert.equal(await leftActive.getByTestId('active-close').count(), 0)
  await shot(page, 'sidebar-desktop-session-actions')
  await startDraft(page)
  assert.equal(await page.locator(viewed).count(), 0)
  await leftActive.or(leftRow).locator('.mg-sidebar-entry').click()
  await leftActive.locator(viewed).waitFor({ timeout: 5000 })
  await page.getByTestId('new-session').click()
  assert.equal(await page.getByTestId('composer-input').inputValue(), 'NEW_SESSION_TEXT', 'the New session text is kept in memory')
  await page.reload()
  await page.getByTestId('new-session').waitFor({ timeout: 15000 })
  await waitBeforeDeadline(async () => (await page.getByTestId('new-session').getAttribute('data-active')) === 'true', 10000, 'the New session after a reload')
  assert.equal(await page.locator(viewed).count(), 0, 'no background session takes focus')
  assert.equal(await page.getByTestId('composer-input').inputValue(), '', 'the in-memory New session draft clears on reload')
  await leftRow.waitFor()
  assert.equal(await leftActive.count(), 0, 'an idle visit is not restored')
  await leftRow.getByTestId('session-entry').click()
  await leftActive.locator(viewed).waitFor({ timeout: 5000 })
  await page.getByTestId('new-session').click()
  await page.getByTestId('composer-input').fill('')
  await shot(page, 'sidebar-desktop-recents')

  assert.deepEqual(errors, [])
})

test('group by project reveals hover actions and retargets an unsent draft', async t => {
  const { observeSubmissions } = await import('./helpers.mjs')
  const { calls, onSocket } = observeSubmissions()
  const { context, page, errors } = await site.open(undefined, { onSocket })
  t.after(() => context.close())
  await ensureProjects(page, 'proj')
  const byId = id => page.getByTestId(id)
  const first = byId('sidebar-list').getByRole('heading').first()
  const picker = first.getByTestId('project-button')
  const rightOf = async (action, label) => {
    const a = await action.boundingBox()
    const b = await label.boundingBox()
    assert.ok(a.x >= b.x + b.width && Math.abs(a.y + a.height / 2 - b.y - b.height / 2) <= 1)
  }
  await rightOf(picker, first.getByRole('button').first())
  assert.equal(await picker.locator('svg path[d="M3 6h18M3 12h18M3 18h18"]').count(), 1)
  await checkGroupMenu(page, 'status')
  await byId('group-project').click()
  await byId('projects-heading').waitFor()

  // The picker restores focus to its trigger. Move focus away so only hover reveals actions.
  const input = byId('composer-input')
  const checkHover = async (label, action) => {
    const opacity = () => action.evaluate(el => getComputedStyle(el).opacity)
    await input.focus()
    await input.hover()
    assert.equal(await opacity(), '0')
    await label.hover()
    assert.equal(await opacity(), '1')
    await rightOf(action, label)
    await input.hover()
    assert.equal(await opacity(), '0')
    await label.hover()
  }
  await byId('new-session').click()
  assert.equal(await byId('empty-session').locator('bdi').getAttribute('title'), projDir)
  const add = byId('projects-add')
  await checkHover(byId('projects-label'), add)
  assert.equal(await add.locator('svg path[d="M18 14v8M14 18h8"]').count(), 1)
  await add.click()
  await byId('project-form').waitFor()
  await page.getByRole('button', { name: 'Cancel', exact: true }).click()
  await byId('project-form').waitFor({ state: 'detached' })

  await input.fill('keep this unsent draft')
  const alpha = byId('project-heading').filter({ has: page.getByTitle(alphaDir, { exact: true }) })
  const plus = alpha.getByTestId('project-new-session')
  await checkHover(alpha.getByTestId('project-toggle'), plus)
  assert.deepEqual(await plus.locator('svg path').evaluateAll(paths => paths.map(p => p.getAttribute('d'))), ['M12 5v14', 'M5 12h14'])
  await plus.click()
  await waitLabel(page, 'alpha')
  assert.equal(await byId('empty-session').locator('bdi').getAttribute('title'), alphaDir)
  assert.equal((await byId('draft-project').innerText()).trim(), 'alpha')
  assert.equal(await input.inputValue(), 'keep this unsent draft')
  assert.equal(await page.getByRole('dialog').count(), 0)
  assert.deepEqual(calls, [])
  assert.deepEqual(errors, [])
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
  await openProjects(a)
  const restorePin = await pinProject(a, false)
  const first = a.getByTestId('project-row').first()
  await first.getByText('proj', { exact: true }).waitFor({ timeout: 10000 })
  await chooseProject(b, 'alpha')
  await first.getByText('alpha', { exact: true }).waitFor({ timeout: 10000 })
  assert.equal(await selectedProject(a), 'proj')
  await chooseProject(a, 'alpha')
  await openProjects(a)
  await chooseProject(b, 'proj')
  await first.getByText('proj', { exact: true }).waitFor({ timeout: 10000 })
  assert.equal(await selectedProject(a), 'alpha')
  assert.equal(await selectedProject(b), 'proj')
  if (restorePin) await pinProject(a, true)
  await a.keyboard.press('Escape')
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
  // Live work can appear before the subscription starts. Wait for both.
  await waitBeforeDeadline(() => working.has(file), 10000, "A's working snapshot or patch")
  await remote.getByTestId('active-spinner').waitFor({ timeout: 10000 })
  finish()
  await doneMark(remote)
  await b.getByTestId('transcript').getByText('SLOW_DONE').waitFor({ timeout: 10000 })
  assert.equal(await a.getByTestId('new-session').getAttribute('data-active'), 'true')
  assert.equal(await selectedProject(a), 'alpha')

  // The narrow drawer still fits both the check and time.
  await a.setViewportSize({ width: 320, height: 640 })
  await openDrawer(a)
  await doneMark(remote)
  const time = await remote.getByTestId('history-time').boundingBox()
  const entry = await remote.getByTestId('active-entry').boundingBox()
  assert.ok(time.x + time.width <= entry.x + entry.width, 'the time fits in the row')
  assert.equal(await remote.getByTestId('active-close').count(), 0)
  assert.deepEqual(errors, [])
})

for (const phone of [false, true]) {
  test(`waiting subtask on ${phone ? 'phone' : 'desktop'} opens only on demand`, async t => {
    const parent = { logicalId: 'parent', session: 'main', indexName: 'Review the change', nativeName: '', title: 'Review the change', status: 'idle',
      phase: 'live', cwd: '/proj', file: '/main', nativeId: 'main', modified: 1 }
    const child = { ...parent, delegatedBy: 'parent', logicalId: 'child', session: 'task',
      indexName: 'Inspect branch', nativeName: '', title: 'Inspect branch', file: '/task', nativeId: 'task', status: 'waiting', hidden: phone }
    const subscriptions = []
    const replies = []
    const { context, page, errors } = await site.open(phone ? { width: 320, height: 640 } : undefined, {
      hasTouch: phone, isMobile: phone,
      routeRPC: () => ({
        request({ method, id, params }) {
          if (method === 'sessions.live') return { id, result: { sessions: [parent, child] } }
          if (method === 'sessions.list') return { id, result: { sessions: [parent] } }
          if (method === 'session.subscribe') {
            subscriptions.push(params.session)
            const task = params.session === child.session
            const dialogs = task ? [{ method: 'confirm', id: 'approval', title: 'Approve inspection?', created: Date.now() }] : []
            return { id, result: { revision: 1, items: [], meta: { ...(task ? child : parent), dialogs,
              busy: task, working: { active: task }, stats: {}, model: { id: 'test' } } } }
          }
          if (method === 'session.dialog') {
            replies.push(params)
            return { id, result: {} }
          }
        },
      }),
    })
    t.after(() => context.close())
    page.setDefaultTimeout(8000)
    if (phone) await openDrawer(page, true)
    const row = page.getByTestId('active').getByRole('listitem')
    await row.getByText(parent.title, { exact: true }).waitFor()
    assert.equal(await page.getByTestId('sidebar').getByText(child.title).count(), 0)
    assert.deepEqual(subscriptions, [])
    await row.locator('.mg-sidebar-entry').click()
    await page.getByTestId('composer-input').fill('draft')
    assert.equal(await page.getByTestId('stop').count(), 0)
    assert.ok(await page.getByTestId('send').isEnabled())
    if (phone) await openDrawer(page, true)
    const answer = row.getByTestId('waiting-subtask')
    if (phone) await answer.tap()
    else await answer.click()
    await page.getByTestId('inline-dialogs').getByText('Approve inspection?').waitFor()
    assert.deepEqual(subscriptions, ['main', 'task'])
    assert.deepEqual(replies, [])
    await page.getByTestId('dialog-no').click()
    await poll(() => replies.length === 1, 5000, 'waiting for the approval reply')
    assert.deepEqual(replies, [{ session: 'task', dialog: 'approval', confirmed: false }])
    assert.deepEqual(errors, [])
  })
}

test('dark theme and the phone drawer', async () => {
  const dark = await site.open({ width: 1440, height: 900 }, { colorScheme: 'dark' })
  await dark.page.getByTestId('sidebar').waitFor()
  await dark.page.getByTestId('history-row').first().waitFor({ timeout: 10000 })
  assert.equal(await dark.page.evaluate(() => document.documentElement.dataset.palette), 'dark')
  await shot(dark.page, 'sidebar-desktop-dark-recents')
  await openProjects(dark.page)
  await shot(dark.page, 'sidebar-desktop-dark')
  assert.deepEqual(dark.errors, [])
  await dark.context.close()

  const { context, page, errors } = await site.open({ width: 390, height: 844 })
  await openDrawer(page)
  await checkGroupMenu(page, 'status')
  await page.getByTestId('group-status').click()
  await page.getByTestId('group-menu').waitFor({ state: 'hidden' })
  await openProjects(page)
  await shot(page, 'sidebar-mobile-drawer')
  // Switching projects keeps the drawer open; only the project list closes.
  const current = await selectedProject(page)
  const other = current === 'alpha' ? 'proj' : 'alpha'
  for (const name of [other, current]) {
    if (name === current) await page.keyboard.press('Escape')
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

// daemon.info.quotaFooter from quotaDisplay: weekly windows render as compact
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

async function usagePage(viewport, colorScheme, { sidebarWidth, quota = quotaFooter(), beforeInfo, locale } = {}) {
  const errors = []
  const routeRPC = () => {
    let infoId = -1
    return {
      request(f) {
        if (['usage.plans', 'usage.unsubscribe', 'usage.setEnabled', 'usage.setSource'].includes(f.method)) {
          errors.push('unexpected RPC in read-only sidebar: ' + f.method)
        }
        if (f.method === 'daemon.info') {
          infoId = f.id
          return beforeInfo?.()
        }
      },
      response(f) {
        if (f.id === infoId && f.result) {
          // Measure available label space independently of short hostnames on the test runner.
          f.result.hostname = 'build-server'
          if (quota) f.result.quotaFooter = quota
          return f
        }
      },
    }
  }
  return site.open(viewport, { colorScheme, locale, hasTouch: viewport.width < 768, prefs: sidebarWidth && { sidebarWidth }, errors, routeRPC })
}

async function checkProjectAlignment(page) {
  await page.getByTestId('recent-label').waitFor({ timeout: 5000 })
  // Compare the controls and footer in the same frame at each desktop and drawer width.
  const layout = await page.getByTestId('sidebar').evaluate(side => {
    const one = (id, suffix = '') => {
      const nodes = side.querySelectorAll(`[data-testid="${id}"]${suffix}`)
      if (nodes.length !== 1) throw new Error(`Expected one ${id}${suffix}, found ${nodes.length}`)
      return nodes[0]
    }
    const rect = node => {
      const r = node.getBoundingClientRect()
      if (!r.width || !r.height || getComputedStyle(node).visibility !== 'visible') throw new Error('Hidden: ' + (node.dataset.testid || node.tagName))
      return r
    }
    const box = (id, suffix) => rect(one(id, suffix))
    const middle = r => r.top + r.height / 2
    const label = box('recent-label')
    const bounds = rect(side)
    const top = box('sidebar-top')
    const footer = one('sidebar-footer')
    return {
      inset: label.x - bounds.x,
      border: getComputedStyle(footer).borderTopWidth,
      settings: one('open-settings').innerText.trim(),
      offsets: {
        daemon: middle(box('daemon-button')) - middle(top),
        search: middle(box('open-resume')) - middle(top),
        dot: box('daemon-dot').left - label.x,
        plus: box('new-session', ' svg').x - label.x,
        gear: box('open-settings', ' svg').x - label.x,
        footer: rect(footer).left - box('recent-heading').left,
      },
    }
  })
  assert.equal(layout.inset, page.viewportSize().width < 768 ? 20 : 16, 'the shared sidebar content inset')
  assert.equal(layout.border, '0px', 'footer has no top separator')
  assert.match(layout.settings, /Settings|设置/)
  for (const [key, delta] of Object.entries(layout.offsets)) assert.ok(Math.abs(delta) <= 1, key + ' offset: ' + delta)
}

test('sidebar keeps the default order and restores folded sections across reloads', async t => {
  let gate
  const { context, page, errors } = await usagePage({ width: 1280, height: 800 }, 'light', {
    sidebarWidth: 220, beforeInfo: () => gate?.promise,
  })
  t.after(() => context.close())
  const list = page.getByTestId('sidebar-list')
  await page.getByTestId('session-entry').first().click()
  await page.getByTestId('active-fold').click()
  const skeleton = page.getByTestId('app-skeleton')
  const placeholders = () => skeleton.locator('[data-sidebar-skeleton]').evaluateAll(elements => elements.map(el =>
    [el.dataset.sidebarSkeleton, el.querySelectorAll('[role="status"] > [aria-hidden="true"]').length]))
  gate = Promise.withResolvers()
  await page.reload()
  await skeleton.waitFor({ timeout: 5000 })
  assert.deepEqual(await placeholders(), [['active', 0], ['recent', 6]])
  await shot(page, 'sidebar-cached-layout')
  gate.resolve()
  await page.getByTestId('active-heading').waitFor({ timeout: 10000 })
  assert.equal(await page.getByTestId('active-fold').getAttribute('aria-expanded'), 'false')
  assert.deepEqual(await list.locator('h2').evaluateAll(nodes => nodes.map(n => n.dataset.testid)), ['active-heading', 'recent-heading'])
  // Separate sections with whitespace rather than horizontal rules.
  const parts = () => list.evaluate(el => [...el.children].filter(n => n.classList.contains('mg-sidebar-part'))
    .map(n => [getComputedStyle(n).borderTopWidth, getComputedStyle(n).marginTop]))
  assert.deepEqual(await parts(), [['0px', '0px'], ['0px', '12px']])
  await page.getByTestId('recent-fold').click()
  gate = Promise.withResolvers()
  await page.reload()
  await skeleton.waitFor({ timeout: 5000 })
  assert.deepEqual(await placeholders(), [['active', 0], ['recent', 0]])
  gate.resolve()
  await page.getByTestId('recent-heading').waitFor({ timeout: 10000 })
  assert.equal(await list.getByTestId('recent-fold').getAttribute('aria-expanded'), 'false')
  assert.deepEqual(await parts(), [['0px', '0px'], ['0px', '12px']])
  assert.deepEqual(errors, [])
})

async function checkSidebarWidth(page, width, scheme) {
  await page.getByTestId('sidebar').waitFor()
  await page.getByTestId('quota-footer').waitFor({ timeout: 10000 })
  await page.getByTestId('history-row').first().waitFor({ timeout: 10000 })
  await page.waitForFunction((w) => Math.abs(document.querySelector('[data-testid="sidebar"]').getBoundingClientRect().width - w) <= 1.5, width, { timeout: 5000 })
  await noOverflow(page, width + 'px')
  await checkProjectAlignment(page)
  const nameWidth = await page.getByTestId('daemon-name').evaluate(el => el.getBoundingClientRect().width)
  assert.ok(nameWidth >= 16, width + 'px: daemon name squeezed to ' + nameWidth)
  assert.equal(await page.getByTestId('quota-meter-more').count(), 0)
  assert.equal(await page.getByTestId('quota-meter').count(), 3)
  const picker = page.getByTestId('project-button')
  assert.ok(await selectedProject(page), 'grouping menu identifies the selected project')
  assert.equal((await picker.innerText()).trim(), '', 'no persistent project name or path')
  assert.equal(await picker.locator('svg').count(), 1)
  await shot(page, 'sidebar-width-' + width + '-' + scheme)
}

test('sidebar widths: narrow and wide stay aligned', async () => {
  // The 288px check shares the dark desktop quota page below.
  for (const width of [220, 420]) {
    const { context, page, errors } = await usagePage({ width: 1440, height: 900 }, 'light', { sidebarWidth: width })
    await checkSidebarWidth(page, width, 'light')
    assert.deepEqual(errors, [])
    await context.close()
  }
})

test('without a daemon quota snapshot the sidebar does not trigger a plan subscription', async () => {
  const { context, page, errors } = await usagePage({ width: 1440, height: 900 }, 'light', { quota: null })
  await page.getByTestId('sidebar-footer').waitFor()
  await page.getByTestId('history-row').first().waitFor({ timeout: 10000 })
  await page.waitForTimeout(500)
  assert.equal(await page.getByTestId('quota-footer').count(), 0)
  assert.deepEqual(errors, [])
  await context.close()
})

test('disabled built-in quota is read-only in both locales and syncs across desktop and phone', { timeout: 45000 }, async t => {
  for (const locale of ['en-US', 'zh-CN']) {
    const { page, context, errors } = await site.open(undefined, { locale })
    t.after(() => context.close())
    page.setDefaultTimeout(8000)
    await sidebarAction(page, 'open-settings')
    const tab = page.getByTestId('settings-tab-usage')
    assert.equal(await tab.innerText(), locale === 'zh-CN' ? '套餐额度' : 'Plan quota')
    await tab.click()
    await page.locator('[data-usage-unavailable]').filter({ hasText: '--no-plan-usage' }).waitFor()
    assert.ok(await page.locator('[data-usage-toggle]').isDisabled())
    await closeSettings(page)
    assert.equal(await page.getByTestId('quota-footer').count(), 0)
    assert.deepEqual(errors, [])
  }

  // Only public RPC frames are replaced. No account, provider or usage
  // subscription is needed in the --no-plan-usage sandbox.
  const settings = { available: true, enabled: false, sources: [] }
  const writes = []
  const unexpected = []
  const week = { instanceId: 'pi', provider: 'codex', item: 'week', label: 'Codex weekly', enabled: true }
  const hours = { ...week, item: '5h', label: 'Codex 5h' }
  function display() {
    if (!settings.enabled || !settings.sources.length) return
    return {
      title: 'QUOTA',
      meters: [{ label: week.label, short: 'Cx', percent: 62 }],
      details: hours.enabled ? [{ label: hours.label, value: '38%' }] : [],
    }
  }

  async function client(mobile) {
    const { page, context, errors } = await site.open(mobile ? { width: 320, height: 640 } : undefined, {
      hasTouch: mobile, isMobile: mobile, locale: mobile ? 'zh-CN' : 'en-US',
      routeRPC() {
        let info
        return {
          request(f) {
            if (f.method === 'daemon.info') info = f.id
            if (!f.method.startsWith('usage.')) return
            if (f.method === 'usage.setEnabled') {
              writes.push([f.method, f.params])
              settings.enabled = f.params.enabled
            } else if (f.method === 'usage.setSource') {
              writes.push([f.method, f.params])
              hours.enabled = f.params.enabled
            } else if (f.method !== 'usage.settings') unexpected.push(f.method)
            return { id: f.id, result: settings }
          },
          response(f) {
            if (f.id === info && f.result) {
              f.result.quotaFooter = display()
              return f
            }
          },
        }
      },
    })
    t.after(() => context.close())
    page.setDefaultTimeout(8000)
    await page.addInitScript(() => { window.__onRPCSocket = push => { window.pushRPC = push } })
    await page.reload()
    await page.getByTestId('draft-project').waitFor()
    async function publish() {
      const footer = display()
      await page.evaluate(frames => frames.forEach(window.pushRPC), [
        { event: 'usage.settingsChanged', data: {} },
        { event: 'usage.footerChanged', data: footer ? { footer } : {} },
      ])
    }
    await sidebarAction(page, 'open-settings')
    await page.getByTestId('settings-tab-usage').click()
    await page.locator('[data-usage-toggle]:not(:checked)').waitFor()
    return { page, publish, errors }
  }

  const desktop = await client(false)
  const phone = await client(true)
  const { page } = desktop
  const mobile = phone.page
  const publish = () => Promise.all([desktop.publish(), phone.publish()])
  await page.locator('[data-usage-toggle]').click()
  await page.locator('[data-usage-toggle]:checked').waitFor()
  await publish()
  await mobile.locator('[data-usage-toggle]:checked').waitFor()
  assert.match(await mobile.getByTestId('settings-usage').innerText(), /自动/)
  await closeSettings(page)
  const footer = page.getByTestId('quota-footer')
  assert.equal(await footer.count(), 0, 'no footer until sources arrive')

  settings.sources = [week, hours]
  await publish()
  await footer.getByText('62%').waitFor()
  await mobile.locator('[data-usage-source]').nth(1).waitFor()
  assert.ok(await mobile.getByTestId('settings-usage').evaluate(el =>
    el.scrollWidth <= el.clientWidth && el.getBoundingClientRect().right <= innerWidth))
  const button = footer.getByRole('button', { name: /^QUOTA:/ })
  const outside = page.getByTestId('new-session')
  const popup = page.getByTestId('quota-footer-detail')
  for (const dismiss of ['escape', 'outside']) {
    await button.hover()
    await page.waitForTimeout(50)
    assert.equal(await popup.isVisible(), false, 'brief hover must not open quota details')
    await popup.getByText('38%').waitFor()
    await outside.hover()
    await popup.waitFor({ state: 'hidden' })
    await button.hover()
    await popup.waitFor()
    await button.click()
    await outside.hover()
    await page.waitForTimeout(300) // Past the unpinned leave delay.
    assert.ok(await popup.isVisible(), 'click pins quota details')
    if (dismiss === 'escape') await page.keyboard.press('Escape')
    else await outside.click()
    await popup.waitFor({ state: 'hidden' })
  }

  await sidebarAction(page, 'open-settings')
  await page.getByTestId('settings-tab-usage').click()
  await page.locator('[data-usage-source]:checked').nth(1).waitFor()
  await mobile.locator('[data-usage-source]').nth(1).tap()
  await mobile.locator('[data-usage-source]:not(:checked)').waitFor()
  await publish()
  await page.locator('[data-usage-source]:not(:checked)').waitFor()
  assert.ok(await page.locator('[data-usage-source]').first().isChecked())
  await closeSettings(page)
  await page.reload()
  await footer.getByRole('button', { name: /Codex weekly 62%/ }).click()
  const detail = page.getByTestId('quota-footer-detail')
  await detail.getByText('62%').waitFor()
  assert.doesNotMatch(await detail.innerText(), /Codex 5h/)
  await closeSettings(mobile)
  if (await mobile.locator('aside[aria-hidden="true"]').count()) await mobile.getByTestId('show-sidebar').tap()
  const phoneQuota = mobile.getByTestId('quota-footer').getByRole('button', { name: /^QUOTA:/ })
  const phoneDetail = mobile.getByTestId('quota-footer-detail')
  await phoneQuota.tap()
  await phoneDetail.getByText('62%').waitFor()
  assert.ok(await phoneDetail.evaluate(el => {
    const r = el.getBoundingClientRect()
    return r.left >= 0 && r.top >= 0 && r.right <= innerWidth && r.bottom <= innerHeight && el.scrollWidth <= el.clientWidth
  }), 'quota details must fit the narrow viewport')
  await phoneQuota.tap()
  await phoneDetail.waitFor({ state: 'hidden' })
  await sidebarAction(mobile, 'open-settings')
  await mobile.getByTestId('settings-tab-usage').tap()
  await mobile.locator('[data-usage-toggle]').tap()
  await mobile.locator('[data-usage-toggle]:not(:checked)').waitFor()
  await publish()
  await footer.waitFor({ state: 'detached' })
  await detail.waitFor({ state: 'hidden' })
  assert.deepEqual(writes, [
    ['usage.setEnabled', { enabled: true }],
    ['usage.setSource', { instanceId: 'pi', provider: 'codex', item: '5h', enabled: false }],
    ['usage.setEnabled', { enabled: false }],
  ])
  assert.deepEqual([...unexpected, ...desktop.errors, ...phone.errors], [])
})

test('a balance-only quota has its own details entry without a quota bar', async t => {
  const quota = { title: 'QUOTA', meters: [], details: [{ label: 'Credits', value: '42' }] }
  const { context, page, errors } = await usagePage({ width: 1440, height: 900 }, 'light', { quota })
  t.after(() => context.close())
  const footer = page.getByTestId('quota-footer')
  await footer.getByTestId('quota-footer-details-entry').waitFor()
  assert.equal(await footer.getByTestId('quota-meter').count(), 0)
  await checkSeparateQuota(page)
  await footer.getByRole('button', { name: 'QUOTA: Credits 42' }).click()
  const detail = page.getByRole('region', { name: 'Remaining quota' })
  assert.match(await detail.getByTestId('quota-footer-detail-row').innerText(), /Credits[\s\S]*42/)
  assert.equal(await detail.locator('.bg-meter-track').count(), 0, 'balance has no bar')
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
  const usage = page.getByTestId('quota-footer')
  await usage.waitFor({ timeout: 10000 })
  const items = usage.getByTestId('quota-meter')
  assert.equal(await items.count(), 2)
  const geometry = await items.evaluateAll((els) =>
    els.map((e) => {
      const logo = e.querySelector('[data-testid="quota-meter-logo"]').getBoundingClientRect()
      const value = e.querySelector('[data-testid="quota-meter-value"]').getBoundingClientRect()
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
  const usage = page.getByTestId('quota-footer')
  await usage.waitFor({ timeout: 10000 })
  const items = usage.getByTestId('quota-meter')
  assert.equal(await items.count(), 3)
  assert.equal(await usage.getByTestId('quota-meter-more').innerText(), '+10')
  assert.equal(await items.first().getByTestId('quota-meter-value').innerText(), '0%')
  await checkSeparateQuota(page)
  await clipShot(page, 'sidebar-usage-overflow-crop', 'sidebar-footer')
  await usage.getByRole('button', { name: /^QUOTA:/ }).click()
  const detail = page.getByRole('region', { name: 'Remaining quota' })
  await detail.waitFor({ timeout: 3000 })
  const metrics = await checkQuotaTracks(detail, quota.meters)
  assert.equal(metrics.scrollsVertically, true, 'overflow popover caps height and scrolls internally')
  await shot(page, 'sidebar-usage-overflow-detail')
  assert.deepEqual(errors, [])
})

// Both the 13-source overflow and the localized three-source popovers
// have a percentage detail followed by an unmetered balance.
async function checkQuotaTracks(detail, meters) {
  const metrics = await detail.evaluate((el) => {
    const meterRows = [...el.querySelectorAll('[data-testid="quota-footer-meter-row"]')]
    const detailRows = [...el.querySelectorAll('[data-testid="quota-footer-detail-row"]')]
    const tracks = [...el.querySelectorAll('.bg-meter-track')].map((t) => t.getBoundingClientRect())
    return {
      overflow: el.scrollWidth > el.clientWidth,
      scrollsVertically: el.scrollHeight > el.clientHeight,
      meterHeights: meterRows.map(row => Math.round(row.getBoundingClientRect().height)),
      logos: el.querySelectorAll('[data-testid="brand-icon"]').length,
      filled: meterRows.map(row => !!row.querySelector('.bg-meter-track > span')),
      detailCount: detailRows.length,
      percentDetailHasBar: !!detailRows[0].querySelector('.bg-meter-track > span'),
      creditsDetailHasBar: !!detailRows[1].querySelector('.bg-meter-track'),
      trackCount: tracks.length,
      trackLefts: [...new Set(tracks.map((r) => Math.round(r.left)))],
      trackWidths: [...new Set(tracks.map((r) => Math.round(r.width)))],
      trackHeights: [...new Set(tracks.map((r) => Math.round(r.height)))],
    }
  })
  assert.equal(metrics.overflow, false, 'popover fits without horizontal scroll')
  assert.deepEqual(metrics.filled, meters.map(m => m.percent > 0), 'only zero meters have an empty track')
  assert.equal(metrics.detailCount, 2)
  assert.equal(metrics.percentDetailHasBar, true, 'percentage detail row renders bar')
  assert.equal(metrics.creditsDetailHasBar, false, 'non-percentage credits row renders without a bar')
  assert.equal(metrics.trackCount, meters.length + 1, 'one bar per meter plus the percentage detail')
  assert.equal(metrics.trackLefts.length, 1, 'all horizontal bars align in one column')
  assert.equal(metrics.trackWidths.length, 1, 'all horizontal bars share one width')
  assert.deepEqual(metrics.trackHeights, [4], 'all progress bars are 4px tall')
  assert.ok(metrics.trackWidths[0] > 0, 'tracks have visible width')
  return metrics
}

async function checkSeparateQuota(page) {
  const quota = page.getByTestId('quota-footer')
  const info = await quota.evaluate(el => {
    const settings = el.parentElement.querySelector('[data-testid="open-settings"]')
    const daemon = document.querySelector('[data-testid="sidebar-top"]').querySelector('[data-testid="daemon-button"]')
    return {
      parent: el.parentElement.dataset.testid,
      gap: el.getBoundingClientRect().left - settings.getBoundingClientRect().right,
      backgrounds: [daemon, el, el.querySelector('button'), settings].map(node => getComputedStyle(node).backgroundColor),
    }
  })
  assert.equal(info.parent, 'sidebar-footer')
  assert.ok(info.gap >= 6, 'separate quota and settings targets: ' + info.gap)
  assert.deepEqual(info.backgrounds, Array(4).fill('rgba(0, 0, 0, 0)'))
}

test('daemon quota gauges and structured detail popover on desktop and phone', async () => {
  for (const [scheme, locale, sidebarWidth] of [['light', 'zh-CN'], ['dark', 'en-US', 288]]) {
    const quota = quotaFooter()
    const { context, page, errors } = await usagePage({ width: 1440, height: 900 }, scheme, { locale, sidebarWidth, quota })
    if (sidebarWidth) await checkSidebarWidth(page, sidebarWidth, scheme)
    const usage = page.getByTestId('quota-footer')
    await usage.waitFor({ timeout: 10000 })
    const trigger = usage.getByRole('button', { name: /^QUOTA:/ })
    const gauges = trigger.getByTestId('quota-meter')
    assert.equal(await gauges.count(), 3)
    // Equally spaced icon-above-percentage items: ~16px neutral icons above ~12px percentages.
    const geometry = await gauges.evaluateAll((els) =>
      els.map((e) => {
        const box = e.getBoundingClientRect()
        const logo = e.querySelector('[data-testid="quota-meter-logo"]')?.getBoundingClientRect()
        const value = e.querySelector('[data-testid="quota-meter-value"]')
        const valueBox = value?.getBoundingClientRect()
        return {
          style: e.getAttribute('data-style'),
          tone: e.getAttribute('data-tone'),
          top: Math.round(box.top),
          right: box.right,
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
    const footer = page.getByTestId('sidebar-footer')
    assert.equal(await footer.getByTestId('daemon-info').count(), 0)
    const settings = await footer.getByTestId('open-settings').boundingBox()
    assert.ok(settings.x + settings.width <= (await usage.boundingBox()).x, 'settings precede gauges')
    await checkSeparateQuota(page)
    await clipShot(page, 'sidebar-usage-bars-' + scheme + '-crop', 'sidebar-footer')
    assert.deepEqual(geometry.map(g => g.tone), ['ok', 'warning', 'danger'])
    // The gauges fit the sidebar on one row, aligned.
    const side = await page.getByTestId('sidebar').evaluate((e) => e.getBoundingClientRect().right)
    assert.equal(new Set(geometry.map(g => g.top)).size, 1, 'one row')
    assert.ok(geometry.every(g => g.right <= side), 'inside the sidebar')
    await page.getByTestId('session-entry').first().click()
    await page.getByTestId('active-entry').first().waitFor()
    await page.mouse.move(600, 250)
    const headings = page.getByTestId('sidebar-list').getByRole('heading')
    assert.equal(await headings.count(), 2)
    await shot(page, 'sidebar-usage-bars-' + scheme)
    const detail = page.getByRole('region', { name: locale === 'zh-CN' ? '剩余额度' : 'Remaining quota' })
    assert.equal(await trigger.getAttribute('aria-expanded'), 'false')
    await trigger.click()
    await detail.waitFor({ timeout: 3000 })
    await checkSeparateQuota(page)
    const text = await detail.innerText()
    assert.ok(text.includes(locale === 'zh-CN' ? '剩余额度' : 'Remaining quota'))
    assert.match(await detail.getByTestId('quota-footer-detail-row').last().innerText(), /Credits[\s\S]*pi[\s\S]*82,334/)
    for (const s of ['Codex', '62%', 'Claude', '12%', 'Gemini Pro', '0%', '84%', '7d', '5h', 'pi', 'agy']) assert.ok(text.includes(s), 'detail lacks ' + s)
    assert.ok(!text.includes('Sonnet') && !text.includes('—'), 'unknown plans stay hidden')
    assert.match(text, locale === 'zh-CN' ? /2d [45]h 后重置/ : /Resets in 2d [45]h/)
    assert.match(text, locale === 'zh-CN' ? /[45]h \d+m 后重置/ : /Resets in [45]h \d+m/)
    // Structured ~45px 2-line rows: 4px bars align cleanly with brand logos on meters and matched 5h detail.
    const tableMetrics = await checkQuotaTracks(detail, quota.meters)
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
  const usage = page.getByTestId('quota-footer')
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
    // RECENTS keeps the relative time on phones, right of the title and inside the row.
    const recentRow = page.getByTestId('history-row').first()
    const time = recentRow.getByTestId('history-time')
    assert.equal(await time.isVisible(), true)
    const [timeBox, titleBox, rowBox] = await Promise.all([time, recentRow.getByTestId('history-title'), recentRow].map(l => l.boundingBox()))
    assert.ok(titleBox.x + titleBox.width <= timeBox.x && timeBox.x + timeBox.width <= rowBox.x + rowBox.width, 'history time at ' + width)
    assert.equal(await page.getByTestId('history-more').first().evaluate(e => getComputedStyle(e).opacity), '0')
    assert.equal(await page.getByTestId('quota-meter-more').count(), 0)
    const bars = usage.getByTestId('quota-meter')
    assert.equal(await bars.count(), 3)
    const boxes = await page.getByTestId('sidebar-footer').evaluate(el =>
      [...el.querySelectorAll('[data-testid="quota-meter"], [data-testid="open-settings"]')]
        .map(node => node.getBoundingClientRect().toJSON()))
    assert.equal(boxes.length, 4)
    assert.ok(boxes.every((box, i) => box.width >= 4 && (i === 0 || box.left >= boxes[i - 1].right)))
    assert.ok(boxes.every(box => Math.abs(box.y + box.height / 2 - boxes[0].y - boxes[0].height / 2) < 1))
    await checkSeparateQuota(page)
    await shot(page, 'sidebar-mobile-usage-' + width)
  }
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
  assert.match(await detail.getByTestId('quota-footer-detail-row').last().innerText(), /Credits[\s\S]*pi[\s\S]*82,334/)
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

const activeFiles = page => page.getByTestId('active-entry').evaluateAll(rows => rows.map(row => row.title))
const activeRowOf = (page, file) => page.getByTestId('active-row').filter({ has: page.locator(`[data-testid="active-entry"][title="${file}"]`) })
const recentRowOf = (page, file) => page.getByTestId('history-row').filter({ has: page.locator(`[data-testid="session-entry"][title="${file}"]`) })

async function newSavedSession(page, text) {
  await page.getByTestId('new-session').click()
  await sendSettled(page, text)
  return activeFileOf(page)
}


async function doneMark(row) {
  const mark = row.locator('[data-testid="state-dot"][data-dot="done"]')
  await mark.waitFor({ timeout: 15000 })
  assert.equal(await row.getByTestId('active-spinner').count(), 0)
  assert.equal(await mark.locator('svg').count(), 1, 'the done mark is a check icon')
  const title = await row.getByTestId('active-title').boundingBox()
  const check = await mark.boundingBox()
  const time = await row.getByTestId('history-time').boundingBox()
  assert.ok(check.x >= title.x + title.width, 'the check follows the title')
  assert.ok(time && time.x >= check.x + check.width, 'the completed session retains its time beside the check')
  return mark
}

// Measure the same narrow off-screen copy with and without a project prefix.
async function checkNarrowTitle(entry, expectedProject) {
  // Publishing the first history page can replace the row after lookup.
  const layout = await poll(() => entry.evaluate(row => {
    if (!row.isConnected) return null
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
  }), 5000, 'no attached sidebar row to measure')
  assert.deepEqual(layout, { name: expectedProject, truncated: true, fits: true, daemon: false })
}

// A hidden action must not pass the overlap check by leaving no boxes.
async function checkActiveRow(li, state) {
  const [project, menu] = await li.evaluate(el => ['row-project', 'history-more'].map(id => {
    const node = el.querySelector(`[data-testid="${id}"]`)
    if (!node?.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true })) return null
    const { left, right, top, bottom, width, height } = node.getBoundingClientRect()
    return width && height ? { left, right, top, bottom } : null
  }))
  assert.ok(project, state + ': project name visible')
  assert.equal(await li.getByTestId('active-close').count(), 0)
  assert.equal(!!menu, state !== 'rest' && state !== 'phone', state + ': menu visibility')
  if (menu) assert.ok(project.right <= menu.left + 0.5 || menu.right <= project.left + 0.5 ||
    project.bottom <= menu.top + 0.5 || menu.bottom <= project.top + 0.5, state + ': project overlaps menu')
}

test("another project's session stays in Idle with its project's name; the menu never overlaps it", async () => {
  const { context, page, errors } = await site.open()
  await ensureProjects(page, 'alpha')
  const file = await newSavedSession(page, 'elsewhere probe')
  await chooseProject(page, 'proj')
  const current = await newSavedSession(page, 'current project probe')
  const li = activeRowOf(page, file)
  await li.waitFor({ timeout: 10000 })
  // The new tab starts below the saved rows until history lists it first.
  const first = page.getByTestId('history').getByTestId('active-row').first()
  await first.and(activeRowOf(page, current)).waitFor({ timeout: 10000 })
  await afterLayout(page)
  assert.equal(await recentRowOf(page, file).count(), 0, 'no duplicate saved session')
  assert.equal(await page.getByTestId('elsewhere').count(), 0)
  assert.equal(await activeRowOf(page, current).getByTestId('row-project').innerText(), 'proj')
  assert.equal(await page.getByTestId('history').getByTestId('active-row').count(), 2)
  await checkNarrowTitle(li.getByTestId('active-entry'), 'alpha')
  const title = li.getByTestId('active-title')
  // This row may be clipped in a long Idle list. Scroll deliberately *before*
  // taking the baseline. Locator.hover() otherwise scrolls it between samples,
  // which measures Playwright's scrolling instead of the actual pointer hover.
  await li.scrollIntoViewIfNeeded()
  const list = page.getByTestId('sidebar-list')
  const scroll = await list.evaluate(el => el.scrollTop)
  const before = await title.boundingBox()

  // At rest the project name shows and the menu does not.
  await page.mouse.move(900, 450)
  await checkActiveRow(li, 'rest')

  // Hover: the menu takes the row's end; the title stays put.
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

  // Phone: actions are available on long press.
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

test('reload restores only the current chat, with independent saved drafts and history order', async () => {
  const { context, page, errors } = await site.open()
  await ensureProjects(page, 'proj')
  const files = []
  for (const name of ['oldest', 'middle', 'latest']) files.push(await newSavedSession(page, 'history ' + name))
  assert.equal(new Set(files).size, 3)
  const [oldest, middle, latest] = files
  const input = page.getByTestId('composer-input')
  await input.fill('DRAFT_LATEST')
  await activeRowOf(page, oldest).getByTestId('active-entry').click()
  assert.equal(await activeFileOf(page), oldest)
  await input.fill('DRAFT_OLDEST')
  await page.reload()
  assert.equal(await activeFileOf(page), oldest)
  await waitBeforeDeadline(async () => await input.inputValue() === 'DRAFT_OLDEST', 5000, 'current draft restored')
  for (const file of [latest, middle]) await recentRowOf(page, file).waitFor()
  assert.deepEqual((await activeFiles(page)).filter(file => files.includes(file)), [oldest])
  const listed = await page.getByTestId('recent-list').locator('.mg-sidebar-entry').evaluateAll(rows => rows.map(row => row.title))
  assert.deepEqual(listed.filter(file => files.includes(file)), [latest, middle, oldest])
  assert.deepEqual(await page.evaluate(() => Object.keys(localStorage).filter(k => k.endsWith(':active'))), [])
  await recentRowOf(page, latest).getByTestId('session-entry').click()
  await waitBeforeDeadline(async () => await input.inputValue() === 'DRAFT_LATEST', 5000, 'background draft restored on demand')
  assert.deepEqual(errors, [])
  await context.close()
})

async function checkSessionSpace(page) {
  const measure = () => page.getByTestId('sidebar-list').evaluate(list => {
    const get = id => list.querySelector(`[data-testid="${id}"]`)
    const recent = get('recent-list')
    recent.scrollTop = recent.scrollHeight
    return {
      end: recent.lastElementChild.getBoundingClientRect().bottom - recent.getBoundingClientRect().bottom,
      recent: recent.clientHeight, history: recent.scrollHeight,
      row: get('history-row').getBoundingClientRect().height, activeRow: get('active-entry').clientHeight,
      heading: Math.min(get('active-heading').clientHeight, get('recent-heading').clientHeight),
      outer: list.scrollHeight - list.clientHeight,
    }
  })
  for (const [width, height] of [[1440, 768], [390, 844]]) {
    await page.setViewportSize({ width, height })
    if (width === 390) {
      // The drawer mounts its own sidebar, initially showing five rows.
      await openDrawer(page)
      await page.getByTestId('recent-load-more').click()
    }
    await page.getByTestId('history-row').first().waitFor()
    const regular = await measure()
    await page.setViewportSize({ width, height: 520 })
    const short = await measure()
    await page.getByTestId('recent-fold').click()
    assert.equal(await page.getByTestId('recent-list').count(), 0)
    await page.getByTestId('recent-fold').click()
    assert.ok(short.recent < regular.recent, 'Idle adapts to a shorter window')
    for (const size of [regular, short]) {
      assert.equal(size.activeRow, size.row)
      assert.equal(size.row, width === 390 ? 40 : 32, 'session row height')
      assert.ok(size.heading >= size.row && size.outer === 0, 'both headings and lists fit')
      assert.ok(Math.abs(size.end) < 1, 'the end of Idle is reachable')
      assert.ok(size.recent >= size.row && size.recent < size.history, 'Recent is visible and scrollable')
    }
  }
}

test('Idle previews five saved rows including visited ones and keeps expanded rows on resize; the sidebar restores the selection and tracks work', async t => {
  const { context, page, errors } = await site.open()
  t.after(() => context.close())
  await ensureProjects(page, 'proj')
  // Fill a page so even a tall drawer must scroll, independent of earlier tests.
  const files = []
  for (let i = 1; i <= 20; i++) {
    await page.getByTestId('new-session').click()
    await sendSettled(page, 'RECENT_' + i)
    files.push(await activeFileOf(page))
  }
  assert.equal(new Set(files).size, 20, 'each send creates a distinct session')
  const recent = page.getByTestId('recent-list')
  const preview = recent.locator('.mg-sidebar-entry')
  const more = page.getByTestId('recent-load-more')
  await more.waitFor({ timeout: 15000 })
  const expected = files.slice(-5).reverse()
  await waitBeforeDeadline(async () => {
    const listed = await preview.evaluateAll(rows => rows.map(row => row.title))
    return listed.length === expected.length && listed.every((file, i) => file === expected[i])
  }, 10000, 'the five most recent visits fill the idle preview')

  // Only the current chat reopens; all other visits are ordinary paged history.
  await page.reload()
  assert.equal(await activeFileOf(page), files.at(-1))
  await recentRowOf(page, files.at(-2)).waitFor()
  assert.equal(await preview.count(), 5)
  assert.deepEqual((await activeFiles(page)).filter(file => files.includes(file)), [files.at(-1)])
  await more.click()
  const allNewListed = async () => {
    const listed = await preview.evaluateAll(entries => entries.map(e => e.title))
    return files.every(file => listed.includes(file))
  }
  await waitBeforeDeadline(allNewListed, 15000, 'all twenty new sessions appear on the first page')
  await page.setViewportSize({ width: 1440, height: 560 })
  await afterLayout(page)
  assert.ok(await allNewListed(), 'short windows scroll rather than truncate history')
  const fixed = () => page.getByTestId('sidebar').evaluate(sidebar =>
    [...sidebar.querySelectorAll('[data-testid="active"], h2, footer')]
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
  // The open drawer also shows hide-sidebar. Wait for its desktop replacement
  // before measuring the list's position in openProjects.
  await page.getByTestId('hide-sidebar').waitFor()
  await page.locator('aside:not([aria-hidden])').getByTestId('sidebar-list').waitFor()

  const view = async (file) => {
    await activeRowOf(page, file).or(recentRowOf(page, file)).locator('.mg-sidebar-entry').click()
    await activeRowOf(page, file).locator(viewed).waitFor({ timeout: 10000 })
  }
  const [s9, s10, s11] = files.slice(-3)

  // Open a saved session in another project, independent of earlier tests.
  await chooseProject(page, 'alpha')
  const other = await newSavedSession(page, 'other project')
  await startDraft(page)
  await view(other)
  await chooseProject(page, 'proj')
  // Idle: no mark at all.
  await view(s11)
  assert.equal(await activeRowOf(page, s11).getByTestId('state-dot').count(), 0, 'an idle session has no dot')
  // Done while you look elsewhere: a green check until it is viewed.
  await view(s10)
  const finishOther = await startStream(t, page)
  // Working: a trailing spinner stays visible beside the actions on hover.
  await view(s9)
  const finishCurrent = await startStream(t, page)
  const running = activeRowOf(page, s9)
  const spinner = running.getByTestId('active-spinner')
  await spinner.waitFor({ timeout: 10000 })
  assert.equal(await running.locator('.mg-sweep').count(), 1)
  assert.equal(await spinner.evaluate((e) => getComputedStyle(e).animationName), 'spin')
  const titleBox = await running.getByTestId('active-title').boundingBox()
  const status = running.getByTestId('row-status')
  const ring = await status.boundingBox()
  assert.ok(ring.x >= titleBox.x + titleBox.width, 'spinner should follow the title')
  assert.equal(await running.getByTestId('history-time').count(), 0)
  await running.hover()
  assert.ok(await spinner.isVisible())
  const hoveredRing = await status.boundingBox()
  const actions = await running.getByTestId('history-more').boundingBox()
  assert.ok(actions.x + actions.width <= hoveredRing.x, 'actions must sit left of the spinner')
  assert.equal(hoveredRing.x, ring.x, 'hover moved the spinner horizontally')
  for (const file of [s9, s10]) {
    const start = await activeRowOf(page, file).getByTestId('active-spinner').evaluate(e => e.getAnimations()[0].startTime)
    assert.equal(start, 0, 'running spinners must share the timeline origin')
  }
  // Playwright may scroll the row into view on hover.
  const hoveredTitle = await running.getByTestId('active-title').boundingBox()
  assert.equal(hoveredTitle.x, titleBox.x, 'hover moved the title horizontally')
  assert.equal(hoveredTitle.width, titleBox.width, 'hover resized the title')
  await activeRowOf(page, s11).hover()
  await spinner.waitFor({ timeout: 2000 })
  assert.equal(await activeRowOf(page, s11).getByTestId('active-spinner').count(), 0)
  assert.equal(await running.getByTestId('state-dot').count(), 0, 'a running session has no dot')
  // Reordering can put the newly finished row under the pointer. Check rest and hover separately.
  const away = page.getByTestId('new-session')
  await away.hover()
  finishOther()
  const finished = activeRowOf(page, s10)
  const check = await doneMark(finished)
  const label = finished.getByTestId('active-title')
  const before = await label.boundingBox()
  await finished.hover()
  const after = await label.boundingBox()
  assert.deepEqual([after.x, after.width], [before.x, before.width])
  const hoveredCheck = await check.boundingBox()
  const controls = await finished.getByTestId('history-more').boundingBox()
  assert.ok(hoveredCheck.x + hoveredCheck.width <= controls.x, 'actions must not cover the check')
  assert.equal(await finished.getByTestId('active-close').count(), 0)
  await away.hover()
  await doneMark(finished)
  await spinner.waitFor({ timeout: 2000 })
  await activeRowOf(page, s11).hover()
  await activeRowOf(page, s11).getByTestId('history-more').waitFor()
  await shot(page, 'sidebar-active-states-light')
  await page.emulateMedia({ colorScheme: 'dark' })
  await activeRowOf(page, s11).hover()
  await shot(page, 'sidebar-active-states-dark')
  assert.equal(await page.getByTestId('history').getByTestId('state-dot').count(), 1, 'completed session is in Idle')
  assert.ok(await page.getByTestId('history').getByTestId('row-project').filter({ hasText: /^alpha$/ }).count())

  finishCurrent()
  await page.getByTestId('transcript').getByText('SLOW_DONE').waitFor({ timeout: 10000 })
  await page.getByTestId('stop').waitFor({ state: 'detached', timeout: 15000 })
  // Switching chats during a new run leaves the task and status intact.
  const finishLast = await startStream(t, page)
  await running.hover()
  assert.ok(await spinner.isVisible())
  assert.equal(await running.getByTestId('active-close').count(), 0)
  await view(s11)
  assert.equal(await page.getByRole('dialog').count(), 0)
  assert.equal(await running.locator('.mg-sweep').count(), 1, 'the task still runs')
  assert.equal(await page.getByTestId('new-session').getAttribute('data-active'), 'false')
  assert.equal(await activeFileOf(page), s11)
  await away.hover()
  finishLast()
  await doneMark(running)

  // Phone: the full row remains available for long press.
  await page.emulateMedia({ colorScheme: 'light' })
  await page.setViewportSize({ width: 390, height: 844 })
  await openDrawer(page)
  assert.equal(await page.getByTestId('active-close').count(), 0)
  await holdRow(page, running.getByTestId('active-entry'))
  await page.getByTestId('menu-rename').waitFor({ timeout: 3000 })
  assert.equal(await activeFileOf(page), s11)
  await page.keyboard.press('Escape')
  await shot(page, 'sidebar-active-phone-light')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, 'sidebar-active-phone-dark')

  // The preceding turn also said SLOW_DONE; reopening must show both replies.
  await running.getByTestId('active-entry').click()
  await page.getByTestId('transcript').getByText('SLOW_DONE').nth(1).waitFor({ timeout: 10000 })
  assert.deepEqual(errors, [])
})

test('transcript scrolling and composer layout stay intact across settings, sidebar toggles and resizes', async () => {
  const { context, page, errors } = await site.open(undefined, {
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
