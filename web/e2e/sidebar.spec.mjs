// Sidebar: projects (set up, add with path completion, pin, switch), RECENTS
// (history threads with rename/delete and paging), ACTIVE (local membership
// and live work, any project, with state dots and an instant close),
// the working sweep, plan usage rings,
// two pages choosing projects independently, and the phone drawer.
// Run: scripts/e2e.sh e2e/sidebar.spec.mjs
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { browserFixture, closeSettings, env, holdRow, pairPage, send, sendSettled, shot, waitBeforeDeadline } from './helpers.mjs'
import { routeRPC } from './rpc.mjs'

const sandbox = process.env.MOGU_E2E ?? ''
const projDir = join(sandbox, 'proj')
const alphaDir = join(projDir, 'alpha')

const site = browserFixture(() => {
  assert.ok(sandbox, 'run through scripts/e2e.sh')
  mkdirSync(alphaDir, { recursive: true })
})

const viewed = '[data-testid="active-entry"][data-active="true"]'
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
  const newTop = () => page.getByTestId('sidebar-list').evaluate((el) => el.getBoundingClientRect().top)
  // Search and New session share the project row, at its right end.
  const row = await page.getByTestId('project-button').boundingBox()
  const search = await page.getByTestId('open-resume').boundingBox()
  const add = await page.getByTestId('new-session').boundingBox()
  for (const b of [search, add]) assert.ok(Math.abs(b.y + b.height / 2 - (row.y + row.height / 2)) <= 1, 'actions sit on the project row')
  assert.ok(row.x + row.width <= search.x && search.x + search.width <= add.x, 'project, search, new session in order')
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
  } else {
    await page.keyboard.press('Escape')
  }
}

test('projects, RECENTS threads and the working sweep', async () => {
  const { context, page, errors } = await site.open()
  // A legacy placement preference must not add a sidebar panel.
  await page.evaluate(() => localStorage.setItem('mogu.web.v1:pref:todosPosition', '"sidebar"'))
  await page.reload()
  await page.getByTestId('composer-input').waitFor({ timeout: 15000 })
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

  // A conversation and a fork (threaded RECENTS row).
  await page.getByTestId('new-session').click()
  await sendSettled(page, 'hi sidebar')
  const layout = await page.getByTestId('active-entry').first().evaluate((row) => {
    // Measure an off-screen copy at a fixed sidebar width, without mutating Vue's DOM.
    const copy = row.cloneNode(true)
    copy.style.cssText = 'position:absolute;left:-2000px;width:240px'
    row.parentElement.append(copy)
    // Every ACTIVE row is in this project on this daemon: no repeated prefix.
    const plain = !copy.querySelector('[data-testid="row-daemon"]') && !copy.querySelector('[data-testid="row-project"]')
    const session = copy.querySelector('[data-testid="active-title"]')
    session.textContent = '一段很长的会话标题'.repeat(10)
    const truncated = session.scrollWidth > session.clientWidth && copy.scrollWidth === copy.clientWidth
    copy.remove()
    return { plain, truncated }
  })
  assert.deepEqual(layout, { plain: true, truncated: true })
  assert.equal(await page.getByTestId('sidebar').getByTestId('todo').count(), 0)

  // RECENTS never marks the viewed session; its ACTIVE row is the highlighted one.
  const sidebar = page.getByTestId('sidebar')
  assert.equal(await sidebar.locator('h2').filter({ hasText: /^(Open|已打开)$/ }).count(), 0)
  await page.locator(viewed).waitFor({ timeout: 10000 })
  assert.equal(await page.locator(viewed).count(), 1)
  const viewedFile = await page.locator(viewed).getAttribute('title')
  const mine = page.locator('[data-testid="history-row"]').filter({ has: page.locator(`[data-testid="session-entry"][title="${viewedFile}"]`) })
  await mine.waitFor({ timeout: 10000 })
  assert.equal(await page.getByTestId('history').locator('[aria-current], .bg-selected').count(), 0, 'RECENTS has no highlighted row')
  await assertListedOnce(page)

  await send(page, '/mogu-fork')
  // The fixture only writes the child file; the next turn's sessions.changed lists it.
  await page.waitForTimeout(300)
  await send(page, 'after fork')
  const child = page.getByTestId('history-row').filter({ hasText: 'FORKED_CHILD' })
  await child.waitFor({ timeout: 15000 })
  const childFile = await child.getByTestId('session-entry').getAttribute('title')
  assert.match(childFile, /-FORKED_CHILD\.jsonl$/)
  // Unopened Pi rows may show the authenticated locator rather than a native
  // display name. Neither is the child prompt or text copied from the parent.
  assert.ok(['FORKED_CHILD', childFile.split('/').at(-1)].includes((await child.getByTestId('history-title').innerText()).trim()))
  assert.equal(await child.getAttribute('data-depth'), '1')
  const forkShot = await shot(page, 'sidebar-desktop-fork')

  // Section headings, active rows and root session titles share one inset.
  const column = await textLeft(page, '[data-testid="history-row"][data-depth="0"] [data-testid="history-title"]')
  const [recentLeft] = await textLeft(page, '[data-testid="recent-label"]')
  const [activeLeft] = await textLeft(page, '[data-testid="active-label"]')
  assert.equal(activeLeft, recentLeft)
  assert.ok((await textLeft(page, '[data-testid="active-title"]')).every(x => x === activeLeft))
  assert.ok(column.length > 0, 'a root session is present')
  for (const left of column) assert.equal(left, recentLeft, 'root title aligned with Recent')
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
  await send(page, '/mogu-slow')
  const working = page.locator('[data-testid="session-entry"][data-state="working"] .mg-sweep')
  await working.first().waitFor({ timeout: 10000 })
  const sweepShot = await shot(page, 'sidebar-desktop-working')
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
  const resumeShot = await shot(page, 'sidebar-desktop-resume')
  await page.keyboard.press('Escape')

  // ACTIVE above RECENTS: the sessions viewed in this page. New session is not a row.
  const left = (await page.locator(viewed).getAttribute('title')) ?? ''
  const activeList = page.getByTestId('active')
  const order = await page.evaluate(() => document.querySelector('[data-testid="active"]').compareDocumentPosition(document.querySelector('[data-testid="history"]')) & Node.DOCUMENT_POSITION_FOLLOWING)
  assert.ok(order, 'ACTIVE sits above RECENTS')
  assert.match(await page.getByTestId('active-label').innerText(), /^(Active|活跃会话)$/)
  // Only ACTIVE shows a count. Both headings fold their lists.
  assert.equal(await page.getByTestId('active-count').innerText(), String(await page.getByTestId('active-row').count()))
  assert.equal(await page.getByTestId('recent-count').count(), 0)
  // The viewed row: a quiet background; its title keeps the normal weight.
  const viewedTitle = await page.locator('[data-testid="active-row"]:has([data-active="true"]) [data-testid="active-title"]').evaluate((e) => getComputedStyle(e).fontWeight)
  assert.ok(Number(viewedTitle) < 500, 'the viewed title is bold: ' + viewedTitle)
  // New session is a solid square matching the search button.
  const newBox = await page.getByTestId('new-session').boundingBox()
  // Project, search and New session share one row, in that order.
  const projBox = await page.getByTestId('project-button').boundingBox()
  const searchBox = await page.getByTestId('open-resume').boundingBox()
  const mid = (b) => b.y + b.height / 2
  assert.ok(Math.abs(mid(projBox) - mid(searchBox)) <= 2 && Math.abs(mid(projBox) - mid(newBox)) <= 2, 'one header row')
  assert.ok(projBox.x + projBox.width <= searchBox.x + 1 && searchBox.x + searchBox.width <= newBox.x + 1, 'project | search | new')
  assert.ok(Math.abs(newBox.width - searchBox.width) <= 1 && Math.abs(newBox.height - searchBox.height) <= 1, 'New session size: ' + newBox.width + 'x' + newBox.height)
  await page.mouse.move(700, 450)
  const idleBg = await page.getByTestId('new-session').evaluate((el) => getComputedStyle(el).backgroundColor)
  assert.equal(idleBg, 'rgba(0, 0, 0, 0)')
  assert.ok(await page.getByTestId('new-session').evaluate(el =>
    el.parentElement.contains(document.querySelector('[data-testid="open-resume"]')) &&
    getComputedStyle(el.parentElement).backgroundColor === 'rgba(0, 0, 0, 0)'))
  await page.getByTestId('new-session').click()
  assert.equal(await page.getByTestId('new-session').getAttribute('data-active'), 'true')
  // It is the current view, but the button is never drawn as selected (a fresh page starts here).
  await page.mouse.move(700, 450) // off the button: only its hover has a background
  const plain = await page.getByTestId('new-session').evaluate((el) => getComputedStyle(el).backgroundColor)
  assert.equal(plain, idleBg, 'New session looks selected')
  assert.equal(await page.locator(viewed).count(), 0)
  assert.equal(await page.locator('[data-testid="tab-close"], [data-testid="open-dot"], [data-testid="open-tab"], [data-testid="pinned-row"]').count(), 0)
  assert.doesNotMatch(await sidebar.innerText(), /标签|\btabs?\b/i)
  const leftRow = page.locator('[data-testid="history-row"]').filter({ has: page.locator(`[data-testid="session-entry"][title="${left}"]`) })
  await leftRow.waitFor({ timeout: 5000 })
  const leftActive = activeList.locator('[data-testid="active-row"]').filter({ has: page.locator(`[data-testid="active-entry"][title="${left}"]`) })
  await leftActive.waitFor({ timeout: 5000 })
  await assertListedOnce(page)
  // The New session keeps its text while another session is viewed.
  await page.getByTestId('composer-input').fill('NEW_SESSION_TEXT')
  await leftActive.getByTestId('active-entry').click()
  await waitBeforeDeadline(async () => (await page.getByTestId('composer-input').inputValue()) !== 'NEW_SESSION_TEXT', 5000, 'the session is viewed')
  const activeIds = async () => activeList.locator('[data-testid="active-entry"]').evaluateAll((els) => els.map((e) => e.getAttribute('title')))
  const orderBefore = await activeIds()
  assert.equal(new Set(orderBefore).size, orderBefore.length, 'listed once: ' + orderBefore)
  // ACTIVE marks are temporary: a running session has a trailing spinner; a run
  // that ends while you look elsewhere gets a green check in the spinner's
  // place until it is viewed.
  await send(page, '/mogu-slow')
  // Abort pauses inputs that were already queued, not a new next on an idle,
  // empty queue. This prompt must reach Pi without a resume action.
  await page.getByTestId('stop').waitFor({ timeout: 10000 })
  await page.getByTestId('new-session').click()
  assert.equal(await page.getByTestId('composer-input').inputValue(), 'NEW_SESSION_TEXT')
  assert.deepEqual(await activeIds(), orderBefore, 'viewing does not reorder ACTIVE')
  const dot = (kind) => leftActive.locator(`[data-testid="state-dot"][data-dot="${kind}"]`)
  await leftActive.getByTestId('active-spinner').waitFor({ timeout: 5000 })
  assert.equal(await leftActive.locator('.mg-sweep').count(), 0)
  const recentSweep = leftRow.locator('.mg-sweep')
  assert.equal(await recentSweep.evaluate((e) => getComputedStyle(e).color), 'rgba(0, 0, 0, 0)', 'the sweep is hidden by a text color')
  assert.equal(await recentSweep.evaluate((e) => e.getAnimations()[0].startTime), 0, 'the sweeps are out of phase')
  assert.equal(await page.getByTestId('sidebar').getByTestId('state-dot').count(), 0, 'no dot while it runs')
  assert.equal(await leftRow.locator('.mg-sweep').count(), 1, 'RECENTS still sweeps a working title')
  await shot(page, 'sidebar-desktop-running-dot')
  await dot('done').waitFor({ timeout: 15000 })
  assert.equal(await leftActive.getByTestId('active-spinner').count(), 0)
  {
    const title = await leftActive.getByTestId('active-title').boundingBox()
    const check = await dot('done').boundingBox()
    assert.ok(check.x >= title.x + title.width, 'the check follows the title')
    assert.equal(await dot('done').locator('svg').count(), 1, 'the done mark is a check icon')
  }
  const unreadShot = await shot(page, 'sidebar-desktop-unread')
  assert.equal(await page.getByTestId('history').getByTestId('state-dot').count(), 0, 'no dots in RECENTS')
  await leftActive.getByTestId('active-entry').click()
  await dot('done').waitFor({ state: 'detached', timeout: 5000 })
  // Hover shows ×; a click closes at once (no confirmation) and views the New session.
  await leftActive.hover()
  const close = leftActive.getByTestId('active-close')
  await close.waitFor()
  const hoverCloseShot = await shot(page, 'sidebar-desktop-active-close')
  await close.click()
  await leftActive.waitFor({ state: 'detached', timeout: 5000 })
  assert.equal(await page.getByRole('dialog').count(), 0, 'no confirmation')
  await leftRow.waitFor() // still in RECENTS: nothing was deleted
  // Reloading on New session restores idle summaries without taking focus.
  await leftRow.getByTestId('session-entry').click()
  await leftActive.waitFor({ timeout: 5000 })
  await page.getByTestId('new-session').click()
  await page.reload()
  await page.getByTestId('new-session').waitFor({ timeout: 15000 })
  await waitBeforeDeadline(async () => (await page.getByTestId('new-session').getAttribute('data-active')) === 'true', 10000, 'the New session after a reload')
  assert.equal(await page.locator(viewed).count(), 0, 'no background session takes focus')
  assert.equal(await page.getByTestId('composer-input').inputValue(), 'NEW_SESSION_TEXT', 'the New session text is kept')
  await leftActive.waitFor()
  assert.equal(await leftActive.getByTestId('active-entry').getAttribute('data-active'), 'false')
  await leftRow.getByTestId('session-entry').click()
  await leftActive.waitFor({ timeout: 5000 })
  await page.getByTestId('new-session').click()
  await page.getByTestId('composer-input').fill('')
  const listShot = await shot(page, 'sidebar-desktop-recents')

  assert.deepEqual(errors, [])
  console.log('screenshots', forkShot, daemonShot, sweepShot, resumeShot, unreadShot, hoverCloseShot, listShot)
  await context.close()
})

test('RECENTS can return to five entries before or after loading the last page', async t => {
  const rows = Array.from({ length: 21 }, (_, i) => ({ logicalId: 'recent-' + i, name: 'Session ' + i, cwd: projDir, modified: 30 - i }))
  const { context, page } = await site.open({ width: 1024, height: 580 }, { routeRPC: () => ({
    request({ id, method, params }) {
      if (method === 'projects.list') return { id, result: { projects: [{ name: 'proj', cwd: projDir }] } }
      if (method !== 'sessions.list' || !params.cwd || params.logicalIds) return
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
  let release, opened
  const second = new Promise(resolve => { release = resolve })
  const { context, page } = await site.open(undefined, { routeRPC: () => ({
    async request({ id, method, params }) {
      if (method === 'session.open') {
        opened = params.logicalId
        return { id, error: { code: 'not_found', message: 'fixture' } }
      }
      if (method !== 'sessions.list' || params.cwd || params.logicalIds) return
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
  const context = await site.browser.newContext({ viewport: { width: 1280, height: 850 }, locale: 'en-US' })
  const deleted = []
  const longBackend = 'instance-with-a-very-long-name-'.repeat(4)
  const discovery = ['pi-one', 'pi-two', 'codex', longBackend].map(instance => ({ instance }))
  const archived = [
    { logicalId: 'a', name: 'Alpha', file: '/fixture/a', cwd: '/p' },
    { logicalId: 'b', name: 'Beta', deleteAll: 'members', cwd: '/other' },
  ]
  let release
  const slow = new Promise(resolve => { release = resolve })
  await routeRPC(context, site.base, () => ({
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
      if (!params.cwd) await slow
      const sessions = params.cwd ? [] : Array.from({ length: params.limit }, (_, i) => ({
        logicalId: 'session-' + i, name: 'Session ' + i, cwd: '/p', source: i ? 'pi-one' : longBackend,
      })).filter(s => !params.source || s.source === params.source)
      return { id, result: { sessions, discovery, total: sessions.length } }
    },
  }))
  try {
    const page = await context.newPage()
    await pairPage(page, site.base)
    await page.getByTestId('composer-input').waitFor()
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
  } finally {
    release()
    await context.close()
  }
})

test('two pages choose projects independently', async () => {
  // Same browser profile (shared localStorage), two pages on one daemon.
  const { context, page: a, errors } = await site.open()
  await ensureProjects(a)
  await chooseProject(a, 'proj')
  const b = await context.newPage()
  b.on('pageerror', (e) => errors.push(String(e)))
  // Pairings are always kept in the context: the new page connects too.
  await b.goto(site.base)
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

  // Work started later on B joins A across projects. The completion dot
  // requires subscription updates, not just a row from sessions.live.
  await a.getByTestId('new-session').click()
  await b.getByTestId('new-session').click()
  await send(b, '/mogu-slow')
  const remote = activeRowOf(a, await activeFileOf(b))
  await remote.getByTestId('active-spinner').waitFor({ timeout: 10000 })
  await remote.locator('[data-dot="done"]').waitFor({ timeout: 15000 })
  assert.equal(await a.getByTestId('new-session').getAttribute('data-active'), 'true')
  assert.equal((await label(a).innerText()).trim(), 'alpha')
  assert.deepEqual(errors, [])
  console.log('screenshots', shotA, shotB)
  await context.close()
})

test('dark theme and the phone drawer', async () => {
  const dark = await site.open({ width: 1440, height: 900 }, { colorScheme: 'dark' })
  await dark.page.getByTestId('sidebar').waitFor()
  await dark.page.getByTestId('history-row').first().waitFor({ timeout: 10000 })
  const darkListShot = await shot(dark.page, 'sidebar-desktop-dark-recents')
  await dark.page.getByTestId('project-button').click()
  await dark.page.getByTestId('project-list').waitFor()
  const darkShot = await shot(dark.page, 'sidebar-desktop-dark')
  assert.deepEqual(dark.errors, [])
  await dark.context.close()

  const { context, page, errors } = await site.open({ width: 390, height: 844 })
  await page.getByRole('button', { name: /sidebar|侧栏/ }).click()
  await page.getByTestId('new-session').waitFor()
  await page.getByTestId('project-button').click()
  await page.getByTestId('project-list').waitFor()
  await page.waitForTimeout(300)
  const drawerShot = await shot(page, 'sidebar-mobile-drawer')
  // Switching projects keeps the drawer open; only the project list closes.
  const current = (await label(page).innerText()).trim()
  const names = await page.getByTestId('project-row').evaluateAll((els) => els.map((e) => e.querySelector('span.text-ui')?.textContent?.trim() ?? ''))
  const other = names.find((n) => n && n !== current)
  assert.ok(other, 'a second project to switch to')
  for (const name of [other, current]) {
    if (!(await page.getByTestId('project-list').isVisible())) await page.getByTestId('project-button').click()
    await page.getByTestId('project-row').filter({ hasText: name }).first().click()
    await waitLabel(page, name)
    await page.getByTestId('project-list').waitFor({ state: 'detached' })
    await page.waitForTimeout(300)
    assert.equal(await page.locator('aside[aria-hidden="true"]').count(), 0, 'the drawer stays open after switching to ' + name)
    await page.getByTestId('new-session').waitFor()
  }
  // Choosing a session closes the drawer.
  await page.getByTestId('session-entry').first().click()
  await page.waitForFunction(() => document.querySelector('aside[aria-hidden="true"]'), null, { timeout: 5000 })
  const closedShot = await shot(page, 'sidebar-mobile-closed')
  assert.deepEqual(errors, [])
  console.log('screenshots', darkListShot, darkShot, drawerShot, closedShot)
  await context.close()
})

// daemon.info.pluginFooter from quotaDisplay: weekly windows are rings,
// balances only appear in the details. Neither requires a client subscription.
const quotaFooter = () => ({
  title: 'QUOTA',
  meters: [
    { label: 'Codex', short: 'Cx', percent: 62, resetAt: Date.now() + 2 * 86_400_000 + 5 * 3_600_000 },
    { label: 'Claude', short: 'Cl', percent: 18, tone: 'warning', resetAt: Date.now() + 5 * 3_600_000 + 12 * 60_000 },
    { label: 'Opus', short: 'Op', percent: 7, tone: 'danger' },
  ],
  details: [{ label: 'Credits', value: '42' }],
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

async function usagePage(viewport, colorScheme, { sidebarWidth, quota = quotaFooter(), modules = false, beforeInfo } = {}) {
  const context = await site.browser.newContext({ viewport, deviceScaleFactor: 1, colorScheme, locale: 'en-US', hasTouch: viewport.width < 768 })
  if (sidebarWidth) await context.addInitScript(widthInit(sidebarWidth), sidebarWidth)
  const errors = []
  await routeRPC(context, site.base, () => {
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
  })
  const page = await context.newPage()
  page.on('pageerror', (e) => errors.push(String(e)))
  page.on('console', (m) => {
    if (m.type() === 'error') errors.push(m.text())
    if (env.token && m.text().includes(env.token)) errors.push('token in the console')
  })
  await pairPage(page, site.base)
  await page.getByTestId('composer-input').waitFor({ timeout: 15000 })
  return { context, page, errors }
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
  assert.ok(Math.abs(right.x + right.width / 2 - plus.x - plus.width / 2) <= 1, 'New aligns with section chevrons')
  await page.getByTestId('plugin-todo.tasks-label').waitFor({ timeout: 5000 })
  const footer = await page.getByTestId('sidebar').evaluate(side => {
    const box = selector => side.querySelector(selector).getBoundingClientRect()
    const dot = box('[data-testid="daemon-dot"]')
    const gear = box('[data-testid="open-settings"] svg')
    const bounds = side.getBoundingClientRect()
    const newSession = box('[data-testid="new-session"] svg')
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
  const shots = []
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
    shots.push(await shot(page, 'sidebar-width-' + width + '-' + scheme))
    assert.deepEqual(errors, [])
    await context.close()
  }
  console.log('screenshots', ...shots)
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

test('a balance-only quota has its own details entry without a weekly ring', async t => {
  const quota = { title: 'QUOTA', meters: [], details: [{ label: 'Credits', value: '42' }] }
  const { context, page, errors } = await usagePage({ width: 1440, height: 900 }, 'light', { quota })
  t.after(() => context.close())
  const footer = page.getByTestId('plugin-footer')
  await footer.getByTestId('plugin-footer-details-entry').waitFor()
  assert.equal(await footer.getByTestId('plugin-meter').count(), 0)
  await checkSeparateQuota(page)
  await footer.getByRole('button', { name: 'QUOTA: Credits 42' }).click()
  const detail = page.getByRole('region', { name: 'QUOTA' })
  assert.match(await detail.getByTestId('plugin-footer-detail-row').innerText(), /Credits\s*42/)
  await page.keyboard.press('Escape')
  await detail.waitFor({ state: 'detached', timeout: 3000 })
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
  assert.ok(info.gap >= 8, 'separate quota and settings targets')
  assert.deepEqual(info.backgrounds, Array(4).fill('rgba(0, 0, 0, 0)'))
}

test('daemon quota rings and independent details on desktop and phone', async () => {
  const shots = []
  for (const scheme of ['light', 'dark']) {
    const { context, page, errors } = await usagePage({ width: 1440, height: 900 }, scheme)
    const usage = page.getByTestId('plugin-footer')
    await usage.waitFor({ timeout: 10000 })
    const trigger = usage.getByRole('button', { name: /^QUOTA:/ })
    const rings = trigger.getByTestId('plugin-meter')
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
    assert.equal((await trigger.innerText()).replace(/\s+/g, ''), 'CxClOp')
    // The daemon is at the left of the footer, the rings and settings at its right.
    const order = await page.getByTestId('sidebar-footer').evaluate((f) =>
      ['daemon-info', 'plugin-footer', 'open-settings'].map((id) => f.querySelector('[data-testid="' + id + '"]').getBoundingClientRect().left),
    )
    assert.ok(order[0] < order[1] && order[1] < order[2], 'footer order: ' + order)
    await checkSeparateQuota(page)
    shots.push(await clipShot(page, 'sidebar-usage-rings-' + scheme + '-crop', 'sidebar-footer'))
    assert.deepEqual(await rings.evaluateAll((els) => els.map((e) => e.getAttribute('data-tone'))), ['ok', 'warning', 'danger'])
    // The rings fit the sidebar on one row, aligned.
    const boxes = await rings.evaluateAll((els) => els.map((e) => e.getBoundingClientRect()).map((r) => ({ top: Math.round(r.top), right: r.right })))
    const side = await page.getByTestId('sidebar').evaluate((e) => e.getBoundingClientRect().right)
    assert.equal(new Set(boxes.map((b) => b.top)).size, 1, 'one row')
    assert.ok(boxes.every((b) => b.right <= side), 'inside the sidebar')
    await page.getByTestId('session-entry').first().click()
    await page.getByTestId('active-entry').first().waitFor()
    await page.mouse.move(600, 250)
    const headings = page.getByTestId('sidebar-list').getByRole('heading')
    assert.equal(await headings.count(), 3)
    assert.deepEqual(await headings.getByTestId(/-label$/).allTextContents(), ['Active', 'Recent', 'TODO'])
    shots.push(await shot(page, 'sidebar-usage-rings-' + scheme))
    const detail = page.getByRole('region', { name: 'QUOTA' })
    assert.equal(await trigger.getAttribute('aria-expanded'), 'false')
    await trigger.click()
    await detail.waitFor({ timeout: 3000 })
    await checkSeparateQuota(page)
    const text = await detail.innerText()
    assert.match(text, /QUOTA/)
    assert.match(await detail.getByTestId('plugin-footer-detail-row').innerText(), /Credits\s*42/)
    for (const s of ['Codex', '62%', 'Claude', '18%', 'Opus', '7%']) assert.ok(text.includes(s), 'detail lacks ' + s)
    assert.ok(!text.includes('Sonnet') && !text.includes('—'), 'unknown plans stay hidden')
    assert.match(text, /2d[45]h/)
    assert.match(text, /[45]h\d+m/)
    assert.equal((text.match(/Resets in/g) ?? []).length, 2, 'no countdown without a reset time')
    shots.push(await shot(page, 'sidebar-usage-detail-' + scheme))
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

  // Phone: the drawer shows the rings; a tap opens the details.
  const { context, page, errors } = await usagePage({ width: 390, height: 844 }, 'light')
  const cdp = await context.newCDPSession(page)
  await cdp.send('Emulation.setSafeAreaInsetsOverride', { insets: { top: 24, bottom: 30 } })
  await page.getByTestId('show-sidebar').tap()
  await page.getByTestId('new-session').waitFor()
  const usage = page.getByTestId('plugin-footer')
  await usage.waitFor({ timeout: 10000 })
  await page.getByTestId('session-entry').first().tap()
  await page.getByTestId('show-sidebar').tap()
  await page.getByTestId('active-entry').first().waitFor()
  await page.waitForTimeout(300)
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
    const rings = usage.getByTestId('plugin-meter')
    assert.deepEqual(await rings.allTextContents(), ['Cx', 'Cl', 'Op'])
    const boxes = await page.getByTestId('sidebar-footer').evaluate(el =>
      [...el.querySelectorAll('[data-testid="daemon-button"], [data-testid="plugin-meter"], [data-testid="open-settings"]')]
        .map(node => node.getBoundingClientRect().toJSON()))
    assert.equal(boxes.length, 5)
    assert.ok(boxes.every((box, i) => box.width >= 28 && (i === 0 || box.left >= boxes[i - 1].right)))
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
    shots.push(await shot(page, 'sidebar-mobile-usage-' + width))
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
  shots.push(await shot(page, 'sidebar-hold-recent'))
  await page.keyboard.press('Escape')
  await usage.getByRole('button', { name: /^QUOTA:/ }).tap()
  const detail = page.getByRole('region', { name: 'QUOTA' })
  await detail.waitFor({ timeout: 3000 })
  assert.match(await detail.getByTestId('plugin-footer-detail-row').innerText(), /Credits\s*42/)
  const box = await detail.evaluate((e) => {
    const r = e.parentElement.getBoundingClientRect()
    return r.toJSON()
  })
  assert.ok(box.left >= 0 && box.right <= 320 && box.top >= 24 && box.bottom <= 844 - 30, 'the details fit the phone safe area')
  shots.push(await shot(page, 'sidebar-mobile-usage-detail'))
  await cdp.detach()
  assert.deepEqual(errors, [])
  console.log('screenshots', ...shots)
  await context.close()
})

/** Wait for the viewed row to have a saved file. */
async function activeFileOf(page) {
  const entry = page.locator(viewed)
  await entry.waitFor({ timeout: 15000 })
  await waitBeforeDeadline(async () => ((await entry.getAttribute('title')) ?? '').endsWith('.jsonl'), 15000, 'the viewed session file')
  return entry.getAttribute('title')
}
const activeRowOf = (page, file) => page.getByTestId('active-row').filter({ has: page.locator(`[data-testid="active-entry"][title="${file}"]`) })
const recentRowOf = (page, file) => page.getByTestId('history-row').filter({ has: page.locator(`[data-testid="session-entry"][title="${file}"]`) })

/** rowBoxes returns the visible boxes of the row's details and of its actions. */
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
      meta: box('[data-testid="row-project"], [data-testid="history-time"]'),
      actions: box('[data-testid="active-close"], [data-testid="history-more"]'),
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

test("another project's session stays on ACTIVE with its project's name; × never meets it", async () => {
  const { context, page, errors } = await site.open()
  await ensureProjects(page)
  await chooseProject(page, 'alpha')
  await page.getByTestId('new-session').click()
  await sendSettled(page, 'elsewhere probe')
  // A new session joins ACTIVE with its first send.
  const file = await activeFileOf(page)
  await chooseProject(page, 'proj')
  // No "Other projects" section; RECENTS holds only this project; ACTIVE keeps it with "alpha /".
  assert.equal(await page.getByTestId('elsewhere').count(), 0)
  assert.equal(await page.getByTestId('history').getByTestId('row-project').count(), 0, 'RECENTS holds only this project')
  const li = activeRowOf(page, file)
  await li.waitFor({ timeout: 10000 })
  // Wait for the session list to settle before measuring.
  await page.getByTestId('history-row').first().waitFor({ timeout: 10000 })
  await page.waitForTimeout(400)
  assert.equal((await li.getByTestId('row-project').innerText()).trim(), 'alpha')
  // A long project name gives way to the title without overflowing the row.
  assert.ok(await li.getByTestId('active-entry').evaluate((row) => {
    const copy = row.cloneNode(true)
    copy.style.cssText = 'position:absolute;left:-2000px;width:240px'
    row.parentElement.append(copy)
    const project = copy.querySelector('[data-testid="row-project"]')
    const session = copy.querySelector('[data-testid="active-title"]')
    project.textContent = '数据分析'
    session.textContent = '一段很长的会话标题'.repeat(10)
    const ordinary = project.scrollWidth === project.clientWidth && session.scrollWidth > session.clientWidth
    project.textContent = project.textContent.repeat(30)
    const oversized = project.scrollWidth > project.clientWidth && session.clientWidth > 50 && copy.scrollWidth === copy.clientWidth
    copy.remove()
    return ordinary && oversized
  }), 'project and title share a narrow row')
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
  await page.waitForTimeout(250)
  const rest = await rowBoxes(li)
  assert.equal(rest.meta.some((m) => m.id === 'row-project'), true, 'project name visible at rest')
  assert.deepEqual(rest.actions, [])

  // Hover: × takes the row's end; the title stays put.
  await page.mouse.move(before.x + before.width / 2, before.y + before.height / 2)
  await page.waitForTimeout(250)
  assert.equal(await list.evaluate(el => el.scrollTop), scroll, 'real pointer hover scrolled the sidebar')
  const hovered = await rowBoxes(li)
  assert.ok(hovered.actions.length >= 1, '× shows on hover')
  assertApart(hovered, 'hover')
  assert.deepEqual(await title.boundingBox(), before, 'the title does not move on hover')
  const hoverShot = await shot(page, 'sidebar-elsewhere-hover')

  // Keyboard focus.
  await page.mouse.move(900, 450)
  await li.locator(':scope > button').focus()
  await page.waitForTimeout(250)
  assertApart(await rowBoxes(li), 'focus')

  // Dark theme.
  await page.emulateMedia({ colorScheme: 'dark' })
  await li.hover()
  await page.waitForTimeout(250)
  assertApart(await rowBoxes(li), 'dark hover')
  const darkShot = await shot(page, 'sidebar-elsewhere-hover-dark')

  // Phone: × always shows and stays clear of the name.
  await page.emulateMedia({ colorScheme: 'light' })
  await page.setViewportSize({ width: 390, height: 844 })
  await page.getByRole('button', { name: /sidebar|侧栏/ }).click()
  await page.getByTestId('new-session').waitFor()
  await page.waitForTimeout(300)
  const phone = await rowBoxes(li)
  assert.equal(phone.meta.some((m) => m.id === 'row-project'), true, 'project name visible on phones')
  assert.ok(phone.actions.length >= 1, '× always shown on phones')
  assertApart(phone, 'phone')
  const phoneShot = await shot(page, 'sidebar-elsewhere-phone')
  await page.emulateMedia({ colorScheme: 'dark' })
  const phoneDarkShot = await shot(page, 'sidebar-elsewhere-phone-dark')

  assert.deepEqual(errors, [])
  console.log('screenshots', hoverShot, darkShot, phoneShot, phoneDarkShot)
  await context.close()
})

test('ACTIVE restores recent activity first and remembers closing an idle session', async () => {
  const { context, page, errors } = await site.open()
  await ensureProjects(page)
  await chooseProject(page, 'proj')
  const files = []
  for (const name of ['oldest', 'middle', 'latest']) {
    await page.getByTestId('new-session').click()
    await sendSettled(page, 'active cache ' + name)
    files.push(await activeFileOf(page))
  }
  assert.equal(new Set(files).size, 3)
  const [oldest, middle, latest] = files
  // Selecting an older session must not change activity order.
  await activeRowOf(page, oldest).getByTestId('active-entry').click()
  assert.equal(await activeFileOf(page), oldest)
  const restored = async expected => {
    await page.reload()
    for (const file of expected) await activeRowOf(page, file).waitFor()
    const order = await page.getByTestId('active-entry').evaluateAll(rows => rows.map(row => row.title))
    assert.deepEqual(order.filter(file => files.includes(file)), expected)
  }
  await restored([latest, middle, oldest])
  await activeRowOf(page, middle).hover()
  await activeRowOf(page, middle).getByTestId('active-close').click()
  await activeRowOf(page, middle).waitFor({ state: 'detached' })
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
    if (width === 390) await page.getByTestId('show-sidebar').click()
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

test('RECENTS previews five rows and keeps expanded rows on resize; ACTIVE restores the selection and tracks work', async () => {
  const { context, page, errors } = await site.open()
  await ensureProjects(page)
  await chooseProject(page, 'proj')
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
  assert.ok((await recentCount()) >= files.length, 'short windows scroll rather than truncate history')
  const recent = page.getByTestId('recent-list')
  const fixed = () => page.getByTestId('sidebar').evaluate(sidebar =>
    [...sidebar.querySelectorAll('[data-testid="active"], h2, [data-testid="sidebar-checklists"], footer')]
      .map(el => [el.getBoundingClientRect().top, el.scrollTop]))
  const positions = await fixed()
  await recent.hover()
  await page.mouse.wheel(0, 1600)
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
  const restored = await page.getByTestId('active-entry').evaluateAll(rows => rows.map(row => row.title))
  assert.deepEqual(restored.filter(file => files.includes(file)).sort(), [...files].sort())
  const view = async (file) => {
    await recentRowOf(page, file).getByTestId('session-entry').click()
    await activeRowOf(page, file).waitFor({ timeout: 10000 })
  }
  const dotOf = async (file) => ((await activeRowOf(page, file).getByTestId('state-dot').count()) ? activeRowOf(page, file).getByTestId('state-dot').getAttribute('data-dot') : null)
  const [s9, s10, s11] = files.slice(8)

  // Another project's session: alpha's from the previous test.
  await chooseProject(page, 'alpha')
  await page.getByTestId('history-row').first().getByTestId('session-entry').click()
  await page.getByTestId('active-row').first().waitFor({ timeout: 10000 })
  await chooseProject(page, 'proj')
  // Idle: no mark at all.
  await view(s11)
  assert.equal(await dotOf(s11), null, 'an idle session has no dot')
  // Done while you look elsewhere: a green check until it is viewed.
  await view(s10)
  await send(page, '/mogu-slow')
  await page.getByTestId('stop').waitFor({ timeout: 10000 })
  // Working: the title stays still and the ring spins on the right until hover.
  await view(s9)
  await send(page, '/mogu-slow')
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
  assert.equal(await dotOf(s9), null, 'a running session has no dot')
  await waitBeforeDeadline(async () => (await dotOf(s10)) === 'done', 15000, 'a green check on the one that finished elsewhere')
  {
    const title = await activeRowOf(page, s10).getByTestId('active-title').boundingBox()
    const check = await activeRowOf(page, s10).getByTestId('state-dot').boundingBox()
    assert.ok(check.x >= title.x + title.width, 'the check follows the title')
  }
  await activeRowOf(page, s11).hover()
  await activeRowOf(page, s11).getByTestId('active-close').waitFor()
  const shots = [await shot(page, 'sidebar-active-states-light')]
  await page.emulateMedia({ colorScheme: 'dark' })
  await activeRowOf(page, s11).hover()
  shots.push(await shot(page, 'sidebar-active-states-dark'))
  assert.equal(await page.getByTestId('history').getByTestId('state-dot').count(), 0, 'no dots in RECENTS')
  assert.ok(await page.getByTestId('active').getByTestId('row-project').filter({ hasText: /^alpha$/ }).count())

  // Closing the running, viewed one: no confirmation; its task goes on (RECENTS still sweeps it),
  // and the next on the list (else the previous) is viewed.
  // (Start a fresh run first, so it is certainly still going when it is closed.)
  await page.getByTestId('stop').waitFor({ state: 'detached', timeout: 15000 })
  await send(page, '/mogu-slow')
  await page.getByTestId('stop').waitFor({ timeout: 10000 })
  await activeRowOf(page, s9).hover()
  await spinner.waitFor({ state: 'hidden', timeout: 2000 })
  const order = await page.getByTestId('active-entry').evaluateAll(rows => rows.map(row => row.title))
  const i = order.indexOf(s9)
  const next = order[i + 1] ?? order[i - 1]
  await activeRowOf(page, s9).getByTestId('active-close').click()
  await activeRowOf(page, s9).waitFor({ state: 'detached', timeout: 5000 })
  assert.equal(await page.getByRole('dialog').count(), 0)
  assert.equal(await recentRowOf(page, s9).locator('.mg-sweep').count(), 1, 'the task still runs')
  assert.equal(await page.getByTestId('new-session').getAttribute('data-active'), 'false')
  assert.equal(await activeRowOf(page, next).getByTestId('active-entry').getAttribute('data-active'), 'true', 'the neighboring session is viewed')

  // Phone: × always shows.
  await page.emulateMedia({ colorScheme: 'light' })
  await page.setViewportSize({ width: 390, height: 844 })
  await page.getByRole('button', { name: /sidebar|侧栏/ }).click()
  await page.getByTestId('new-session').waitFor()
  await page.waitForTimeout(300)
  assert.ok(await activeRowOf(page, s11).getByTestId('active-close').isVisible(), '× always shown on phones')
  shots.push(await shot(page, 'sidebar-active-phone-light'))
  await page.emulateMedia({ colorScheme: 'dark' })
  shots.push(await shot(page, 'sidebar-active-phone-dark'))

  assert.deepEqual(errors, [])
  console.log('screenshots', ...shots)
  await context.close()
})

test('legacy placement settings leave transcript scrolling and composer layout intact', async () => {
  const { context, page, errors } = await site.open()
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
    await routeRPC(context, site.base, () => ({
      response(frame) {
        const meta = frame.result?.meta ?? frame.data?.meta
        if (meta?.working) meta.working.turn = 12
        return frame
      },
    }))
    await page.evaluate(() => localStorage.setItem('mogu.web.v1:pref:todosPosition', '"topRight"'))
    await page.reload()
    await input.waitFor({ timeout: 15000 })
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
  await send(page, '/mogu-stream-until-abort')
  await page.getByTestId('header-ctx').waitFor({ timeout: 5000 })
  await page.getByTestId('task-stats').waitFor({ timeout: 5000 })
  const metrics = page.getByTestId('task-metrics')
  const box = await metrics.boundingBox()
  const column = await page.getByTestId('composer-column').boundingBox()
  assert.ok(box.width > 0 && box.x >= column.x && box.x + box.width <= column.x + column.width)
  assert.ok(box.x + box.width <= 320 && box.y + box.height <= column.y)
  assert.match(await page.getByTestId('task-stats').innerText(), /turn|轮/)
  console.log('phone metrics', await shot(page, 'phone-metrics-320'))
  await page.getByTestId('task-time').click()
  assert.equal(await page.getByTestId('run-details').count(), 0)
  await page.getByTestId('stop').click()
  await metrics.waitFor({ state: 'detached', timeout: 5000 })
  assert.deepEqual(errors, [])
})
