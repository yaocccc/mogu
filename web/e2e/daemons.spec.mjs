// Several daemons in one page, against two sandbox mogud (fake Pi): add a
// second daemon from the switcher, run something there, switch back and see
// it running in the list, restore each daemon's selected session and draft,
// see a stopped daemon as offline, and stay on the last daemon after a reload.
import { test, after } from 'node:test'
import assert from 'node:assert/strict'
import { randomBytes } from 'node:crypto'
import { unlinkSync, writeFileSync } from 'node:fs'
import { hostname } from 'node:os'
import { join } from 'node:path'
import { browserFixture, env, startDraft, pairForm, pairedInto, send, setupProject, shot, startDaemon, waitBeforeDeadline } from './helpers.mjs'

let b
const site = browserFixture(async () => {
  b = await startDaemon('b')
  assert.notEqual(b.token, env.token, 'the second daemon has its own token')
})
after(() => b?.stop())

const input = (page) => page.getByTestId('composer-input')
const userMessage = (page, text) => page.locator('[data-role="user"]', { hasText: text })
const row = (page, name) => page.getByTestId('daemon-row').filter({
  has: page.getByTestId('daemon-row-name').and(page.getByText(name, { exact: true })),
})

/** The list keeps the same room above its first row and below its last one. */
async function assertListRoom(page) {
  const room = await page.getByTestId('daemon-panel').evaluate((panel) => {
    const rows = [...panel.querySelectorAll('[data-testid="daemon-row"]')]
    const head = panel.querySelector('[data-testid="daemon-list"]').previousElementSibling.querySelector('h3').getBoundingClientRect()
    const add = panel.querySelector('[data-testid="daemon-add"]').parentElement.getBoundingClientRect()
    return { above: rows[0].getBoundingClientRect().top - head.bottom, below: add.top - rows[rows.length - 1].getBoundingClientRect().bottom }
  })
  assert.ok(room.below >= 4, 'the last daemon touches the line above "Add daemon": ' + JSON.stringify(room))
  assert.ok(Math.abs(room.below - room.above) <= 1, 'room above and below the list differ: ' + JSON.stringify(room))
}

/** connectedTo waits until the toolbar names the daemon and the view is back. */
async function connectedTo(page, name) {
  await page.locator('[data-testid="daemon-button"][data-state="open"]').waitFor({ timeout: 15000 })
  await waitBeforeDeadline(async () => (await page.getByTestId('daemon-name').innerText()).trim() === name, 10000, 'daemon ' + name)
  await input(page).or(page.getByTestId('home')).waitFor({ timeout: 10000 })
}

async function openSwitcher(page) {
  await page.getByTestId('daemon-button').click()
  await page.getByTestId('daemon-panel').waitFor({ timeout: 3000 })
}

test('workspace skeleton spans a daemon switch and a page reload until the viewed session is restored', async t => {
  // Hold real requests before they reach the sandbox; never rely on network timing.
  const gates = new Map()
  function hold(method) {
    let release, reached = false
    const pending = new Promise(resolve => { release = resolve })
    gates.set(method, () => { reached = true; return pending })
    return async () => {
      await waitBeforeDeadline(() => reached, 5000, method)
      gates.delete(method)
      release()
    }
  }
  let refuseSync = false, refuseOpen = false
  const { page, context, errors } = await site.open(undefined, {
    daemons: [b.url],
    prefs: { sidebarWidth: 220 },
    routeRPC: () => ({ async request({ method, id }) {
      await gates.get(method)?.()
      if (refuseSync && method === 'session.subscribe') return { id, error: { code: 'unavailable', message: 'fixture refused' } }
      if (refuseOpen && method === 'session.open') return { id, error: { code: 'unavailable', message: 'fixture refused' } }
    } }),
  })
  t.after(() => context.close())
  await setupProject(page)
  await send(page, 'SKELETON_SESSION')
  await page.getByText('Fixture prompt completed').last().waitFor({ timeout: 15000 })
  await openSwitcher(page)
  await page.getByTestId('daemon-add').click()
  await page.getByTestId('connect-url').fill(b.url)
  await pairForm(page, b)
  await page.getByTestId('home').waitFor()
  await startDraft(page)
  await input(page).fill('B_DRAFT')
  await openSwitcher(page)
  const address = row(page, new URL(b.url).host).getByTestId('daemon-row-name')
  assert.ok(await address.evaluate(el => el.scrollWidth <= el.clientWidth), 'the current daemon port is visible at 220px')
  const shell = page.getByTestId('app-skeleton')
  const body = page.getByTestId('transcript-skeleton')
  const message = userMessage(page, 'SKELETON_SESSION')
  const connectA = hold('daemon.info')
  const openA = hold('session.open')
  await row(page, new URL(env.url).host).locator('[data-daemon-row]').click()
  await shell.waitFor()
  assert.equal(await input(page).count(), 0)
  assert.equal(await shell.locator('.mg-sidebar').count(), 1)
  assert.equal(await shell.getByTestId('floating-skeleton').count(), 0)
  console.log('desktop skeleton', await shot(page, 'workspace-skeleton-desktop'))
  const projectsA = hold('projects.list')
  const historyA = hold('sessions.list')
  await connectA()
  await input(page).waitFor()
  await body.waitFor()
  await page.getByTestId('project-skeleton').waitFor()
  await projectsA()
  await page.getByTestId('project-button').waitFor()
  const recentSkeleton = page.getByTestId('history-skeleton')
  await recentSkeleton.waitFor()
  assert.equal(await recentSkeleton.locator(':scope > div').count(), 6)
  await historyA()
  await page.getByTestId('history-skeleton').waitFor({ state: 'hidden' })
  assert.equal(await shell.count(), 0)
  assert.equal(await input(page).inputValue(), '')
  assert.equal(await page.getByTestId('dashboard').count(), 0)
  await openA()
  await message.waitFor()
  assert.equal(await body.count(), 0)

  await page.setViewportSize({ width: 360, height: 720 })
  const rejoin = hold('daemon.info')
  const sync = hold('session.subscribe')
  await page.reload()
  await shell.waitFor()
  assert.equal(await shell.locator('.mg-sidebar').count(), 0)
  assert.equal(await shell.locator('button, input, textarea').count(), 0)
  const controls = shell.getByTestId('floating-skeleton')
  const group = await controls.getByTestId('skeleton-title').boundingBox()
  assert.equal(group.height, 40)
  const box = await shell.getByTestId('composer-skeleton').boundingBox()
  assert.equal(box.height, 90, 'the skeleton reserves both rows of the phone composer')
  assert.equal(await body.evaluate(el => getComputedStyle(el).paddingTop), '56px')
  console.log('phone skeleton', await shot(page, 'workspace-skeleton-phone'))
  await rejoin()
  await input(page).waitFor()
  await body.waitFor()
  assert.equal(await page.getByTestId('transcript').count(), 0)
  assert.deepEqual(await page.getByTestId('composer-box').boundingBox(), box)
  const title = await page.getByTestId('header-menu').boundingBox()
  assert.equal(title.x, group.x)
  assert.equal(title.y, group.y)
  assert.equal(title.height, group.height)
  await sync()
  await message.waitFor()
  assert.equal(await body.count(), 0)

  const retry = page.getByText('Retry sync', { exact: true })
  async function reloadWithRefusal() {
    await page.reload()
    // The error toast covers the phone header until dismissed or expired.
    const alert = page.getByTestId('toasts').getByRole('alert').filter({ hasText: 'fixture refused' })
    await alert.getByRole('button').click()
    await alert.waitFor({ state: 'detached' })
    await page.getByTestId('header-menu').click()
    await retry.waitFor()
  }
  refuseSync = true
  await reloadWithRefusal()
  assert.equal(await body.count(), 0)
  refuseSync = false
  await retry.click()
  await message.waitFor()

  // A refused open while connected ends the skeleton; Retry sync opens it again.
  refuseOpen = true
  await reloadWithRefusal()
  assert.equal(await body.count(), 0)
  assert.equal(await shell.count(), 0)
  refuseOpen = false
  await retry.click()
  await message.waitFor()
  assert.equal(await body.count(), 0)
  assert.deepEqual(errors, [])
})

test('phone: pairing enters the machine; opt into following it after reload, without switching to it', async t => {
  const { page, context, errors } = await site.open({ width: 320, height: 680 }, { daemons: [b.url] })
  t.after(() => context.close())
  await page.getByTestId('show-sidebar').click()
  await openSwitcher(page)
  await page.getByTestId('daemon-add').click()
  await page.getByTestId('connect-url').fill(b.url)
  // Approved on B's host: the page enters B by itself, no list or extra tap.
  await pairForm(page, b)
  assert.equal(await page.getByTestId('daemon-panel').count(), 0, 'the switcher stayed open after pairing')
  await page.getByTestId('show-sidebar').click()
  await openSwitcher(page)
  await row(page, new URL(b.url).host).getByTestId('daemon-edit').click()
  const name = 'build-server-'.repeat(4)
  await page.getByTestId('connect-name').fill(name)
  await page.getByTestId('daemon-follow').check()
  await page.getByTestId('connect-submit').click()
  await row(page, name).getByTestId('daemon-follow-label').waitFor()
  // Back to A as the workspace, then reload: B is followed, not entered.
  await row(page, hostname()).locator('[data-daemon-row]').click()
  await pairedInto(page, env.url)
  const dials = []
  page.on('websocket', socket => dials.push(socket.url()))
  await page.reload()
  await input(page).waitFor()
  // Before opening the panel: this is a background feed, not a status probe.
  await waitBeforeDeadline(() => dials.includes(b.url), 5000, 'startup observation')
  assert.deepEqual(dials, [env.url, b.url])
  await page.getByTestId('show-sidebar').click()
  await openSwitcher(page)
  await row(page, name).getByTestId('daemon-follow-label').waitFor()
  assert.equal(await row(page, hostname()).getAttribute('data-current'), 'true')
  assert.equal(await row(page, name).evaluate(el => el.scrollWidth === el.clientWidth), true)
  assert.ok((await row(page, name).getByTestId('daemon-edit').boundingBox()).width >= 40)
  assert.deepEqual(errors, [])
})

test('switch between two daemons, each with its own sessions and drafts', async t => {
  const activeFile = async (page) => {
    const entry = page.locator('[data-testid="active-entry"][data-active="true"]')
    await entry.waitFor({ timeout: 15000 })
    await waitBeforeDeadline(async () => ((await entry.getAttribute('title')) ?? '').endsWith('.jsonl'), 15000, 'the session file')
    return entry.getAttribute('title')
  }
  const shots = []
  const { context, page, errors } = await site.open({ width: 1440, height: 900 }, { daemons: [b.url] })
  t.after(() => context.close())
  await setupProject(page)
  await connectedTo(page, hostname())

  // ---- daemon A: a message, then an unsent draft ----
  await send(page, 'HELLO_FROM_A')
  await page.getByText('Fixture prompt completed').last().waitFor({ timeout: 15000 })
  const fileA = await activeFile(page)
  const projectA = await page.getByTestId('project-button').getAttribute('data-project')
  assert.equal(await page.getByTestId('row-daemon').count(), 0)
  await input(page).fill('UNSENT_ON_A')

  // ---- add daemon B from the switcher: paired (PIN, check code approved on its host), saved, then connected ----
  await openSwitcher(page)
  await assertListRoom(page)
  shots.push(await shot(page, 'daemons-desktop-one'))
  await page.getByTestId('daemon-add').click()
  await page.getByTestId('connect-url').fill(b.url)
  await pairForm(page, b)
  await page.getByTestId('home').waitFor()
  await startDraft(page)
  await connectedTo(page, new URL(b.url).host)
  // Two connections, but only A has a row. Don't label a single host.
  assert.equal(await page.getByTestId('row-daemon').count(), 0)
  // Name it in the switcher (a name of its own).
  await openSwitcher(page)
  await row(page, new URL(b.url).host).getByTestId('daemon-edit').click()
  await page.getByTestId('connect-name').fill('Daemon B')
  await page.getByTestId('connect-submit').click()
  await page.keyboard.press('Escape')
  await connectedTo(page, 'Daemon B')
  await setupProject(page, 'Beta')
  assert.notEqual(await input(page).inputValue(), 'UNSENT_ON_A', 'A’s draft does not follow to B')
  await assert.rejects(userMessage(page, 'HELLO_FROM_A').waitFor({ timeout: 500 }))

  // ---- B: a question that waits, and a run that streams across switches ----
  await send(page, '/mogu-select')
  await page.getByTestId('inline-dialogs').waitFor({ timeout: 10000 })
  await page.getByTestId('new-session').click()
  // Keep B busy until we return to its chat, independent of browser speed.
  const id = randomBytes(16).toString('hex')
  const gate = join(b.root, 'hold-slow-' + id)
  const prompt = '/mogu-gated-slow ' + id
  writeFileSync(gate, '', { flag: 'wx' })
  let held = true
  t.after(() => { if (held) unlinkSync(gate) })
  await send(page, prompt)
  await page.getByText(`slow0 (hold-slow-${id})`).waitFor({ timeout: 10000 })
  const fileB = await activeFile(page)

  // ---- both machines, running and waiting before idle, without a setup step ----
  const hosts = page.getByTestId('row-daemon')
  const hostNames = ['Daemon B', 'Daemon B', hostname()]
  const waiting = page.locator('[data-testid="active-row"][data-state="waiting"]')
  const activeA = page.locator(`[data-testid="active-entry"][title="${fileA}"]`)
  const activeBSelector = `[data-testid="active-entry"][title="${fileB}"]`
  const activeB = page.locator(activeBSelector)
  assert.deepEqual(await hosts.allTextContents(), hostNames)
  // History can replace the live row while B is still running. Resolve it and
  // measure the clone in one browser call, before the row can be detached.
  const longNamesFit = await page.evaluate(selector => {
    const rows = document.querySelectorAll(selector)
    if (rows.length !== 1) throw new Error(`Expected one active B entry, got ${rows.length}`)
    const row = rows[0]
    const copy = row.cloneNode(true)
    copy.style.cssText = 'position:absolute;left:-2000px;width:240px'
    row.parentElement.append(copy)
    const host = copy.querySelector('[data-testid="row-daemon"]')
    const project = copy.querySelector('[data-testid="row-project"]')
    const title = copy.querySelector('[data-testid="active-title"]')
    host.textContent = project.textContent = title.textContent = 'long-name'.repeat(20)
    const fits = host.scrollWidth > host.clientWidth && project.scrollWidth > project.clientWidth
      && title.clientWidth > 65 && copy.scrollWidth === copy.clientWidth
    copy.remove()
    return fits
  }, activeBSelector)
  assert.equal(longNamesFit, true)
  const projects = page.getByTestId('active-row').getByTestId('row-project')
  assert.deepEqual(await projects.allTextContents(), ['Beta', 'Beta', projectA])
  await openSwitcher(page)
  await row(page, hostname()).locator('[data-daemon-row]').click()
  await connectedTo(page, hostname())
  await waiting.getByTestId('active-entry').waitFor({ timeout: 5000 })
  const waitingTitle = await waiting.getByTestId('active-title').boundingBox()
  const dot = await waiting.getByTestId('waiting-mark').boundingBox()
  assert.ok(dot.x >= waitingTitle.x + waitingTitle.width, 'the waiting dot follows the title')
  assert.equal(await waiting.getByTestId('history-time').count(), 0)
  assert.deepEqual(await hosts.allTextContents(), hostNames)
  assert.deepEqual(await projects.allTextContents(), ['Beta', 'Beta', projectA])
  const titleB = await activeB.getByTestId('active-title').textContent()
  assert.equal(await activeB.getByTestId('active-row-label').getAttribute('title'), 'Daemon B Beta/' + titleB)
  shots.push(await shot(page, 'daemons-active'))
  assert.equal(await activeFile(page), fileA)
  await userMessage(page, 'HELLO_FROM_A').waitFor({ timeout: 10000 })
  await waitBeforeDeadline(async () => (await input(page).inputValue()) === 'UNSENT_ON_A', 5000, 'A’s draft')
  await openSwitcher(page)
  const rowB = row(page, 'Daemon B')
  await waitBeforeDeadline(async () => (await rowB.getAttribute('data-status')) === 'online', 3000, 'B online')
  assert.match(await rowB.getByTestId('daemon-row-working').innerText(), /1/)
  assert.match(await rowB.getByTestId('daemon-row-waiting').innerText(), /\? 1/)
  assert.equal(await row(page, hostname()).getAttribute('data-current'), 'true')
  await assertListRoom(page)
  shots.push(await shot(page, 'daemons-desktop-light'))
  await page.emulateMedia({ colorScheme: 'dark' })
  if (env.shots) await page.waitForTimeout(150)
  shots.push(await shot(page, 'daemons-desktop-dark'))
  await page.emulateMedia({ colorScheme: 'light' })

  // ---- to B again: both sessions are in progress ----
  await rowB.locator('[data-daemon-row]').click()
  await connectedTo(page, 'Daemon B')
  assert.equal(await activeFile(page), fileB)
  await userMessage(page, prompt).waitFor({ timeout: 10000 })
  await page.getByTestId('active').locator(`[data-testid="active-entry"][title="${fileB}"]`).waitFor({ timeout: 10000 })

  // ---- selecting A's chat leaves B's workspace intact ----
  await activeA.click()
  await userMessage(page, 'HELLO_FROM_A').waitFor()
  await connectedTo(page, 'Daemon B')
  assert.equal(await page.getByTestId('project-button').getAttribute('data-project'), 'Beta')
  assert.equal(await page.getByTestId('active').locator(`[title="${fileB}"]`).count(), 1)
  // Explicitly choose A, then view B's question without leaving A.
  await openSwitcher(page)
  await row(page, hostname()).locator('[data-daemon-row]').click()
  await connectedTo(page, hostname())
  const recentA = page.getByTestId('history').locator(`[data-testid="active-entry"][title="${fileA}"]`)
  await recentA.waitFor()
  const list = await page.getByTestId('sidebar-list').elementHandle()
  // Force enough overflow to check actual scroll preservation, even on a tall desktop.
  const offset = await list.evaluate(el => {
    el.style.maxHeight = '120px'
    el.scrollTop = 20
    return el.scrollTop
  })
  assert.ok(offset > 0)
  await waiting.getByTestId('active-entry').evaluate(el => el.click())
  await connectedTo(page, hostname())
  await page.getByTestId('inline-dialogs').getByText('Pick a fruit').waitFor({ timeout: 10000 })
  assert.equal(await list.evaluate(el => el.isConnected && el.scrollTop), offset)
  await list.evaluate(el => { el.style.maxHeight = '' })
  assert.deepEqual(await hosts.allTextContents(), hostNames)
  assert.equal(await page.getByTestId('project-button').getAttribute('data-project'), projectA)
  assert.equal(await recentA.count(), 1)
  await openSwitcher(page)
  assert.equal(await row(page, hostname()).getAttribute('data-current'), 'true')
  assert.equal(await rowB.getAttribute('data-current'), null)
  await page.keyboard.press('Escape')

  // Switch away without dismissing the question. Its daemon still reports it.
  await recentA.click()
  await userMessage(page, 'HELLO_FROM_A').waitFor()
  await connectedTo(page, hostname())
  await waiting.hover()
  assert.equal(await waiting.getByTestId('active-close').count(), 0)
  assert.ok(await waiting.getByTestId('waiting-mark').isVisible())
  assert.equal(await activeFile(page), fileA)
  await openSwitcher(page)
  assert.match(await rowB.getByTestId('daemon-row-waiting').innerText(), /\? 1/)
  await page.keyboard.press('Escape')
  await activeB.click()
  await userMessage(page, prompt).waitFor({ timeout: 10000 })
  await connectedTo(page, hostname())
  assert.equal(await activeFile(page), fileB)
  assert.deepEqual(await hosts.allTextContents(), hostNames)
  unlinkSync(gate)
  held = false
  await page.getByText('SLOW_DONE').waitFor({ timeout: 15000 })
  await send(page, 'TO_B_FROM_A')
  await userMessage(page, 'TO_B_FROM_A').waitFor({ timeout: 10000 })
  assert.equal(await activeFile(page), fileB)
  assert.equal(await recentA.count(), 1)
  await page.getByTestId('new-session').click()
  await waitBeforeDeadline(async () => (await page.locator('[data-testid="active-entry"][data-active="true"]').count()) === 0, 5000, 'new draft in A')
  await send(page, 'NEW_IN_A')
  await userMessage(page, 'NEW_IN_A').waitFor()
  const created = await activeFile(page)
  await page.getByTestId('history').locator(`[data-testid="active-entry"][title="${created}"]`).waitFor()
  assert.equal(await page.getByTestId('project-button').getAttribute('data-project'), projectA)
  await activeB.click()
  await userMessage(page, 'TO_B_FROM_A').waitFor()

  // /project must offer the workspace's projects, never the chat's.
  await send(page, '/project')
  const projectRows = page.getByTestId('project-row')
  await projectRows.filter({ hasText: projectA }).first().waitFor()
  assert.equal(await projectRows.filter({ hasText: 'Beta' }).count(), 0)
  await projectRows.filter({ hasText: projectA }).first().click()
  await page.getByTestId('project-list').waitFor({ state: 'hidden' })
  assert.equal(await page.getByTestId('project-button').getAttribute('data-project'), projectA)
  await activeB.click()
  await userMessage(page, 'TO_B_FROM_A').waitFor()

  // Home leaves the remote chat without closing it; the next session belongs to A.
  await page.getByTestId('header-menu').click()
  await page.getByTestId('header-menu-copy-cwd').waitFor()
  assert.equal(await page.getByTestId('header-menu-close').count(), 0)
  await page.keyboard.press('Escape')
  await page.getByTestId('open-home').click()
  await page.getByTestId('home').waitFor()
  assert.equal(await input(page).count(), 0)
  await startDraft(page)
  await waitBeforeDeadline(async () => await input(page).isEnabled() && (await page.locator('[data-testid="active-entry"][data-active="true"]').count()) === 0, 5000, 'workspace composer after Home')
  await send(page, 'AFTER_GUEST_HOME')
  await userMessage(page, 'AFTER_GUEST_HOME').waitFor()
  const afterHome = await activeFile(page)
  await page.getByTestId('history').locator(`[data-testid="active-entry"][title="${afterHome}"]`).waitFor()

  // A's earlier chat is now ordinary history, not a restored view.
  await page.getByTestId('history').locator(`[data-testid="session-entry"][title="${fileA}"]`).click()
  await userMessage(page, 'HELLO_FROM_A').waitFor()
  await connectedTo(page, hostname())
  await b.stop()
  await openSwitcher(page)
  await waitBeforeDeadline(async () => (await rowB.getAttribute('data-status')) === 'offline', 8000, 'B offline')
  shots.push(await shot(page, 'daemons-desktop-offline'))

  // ---- switching to the stopped daemon fails; "Back" returns to A ----
  await rowB.locator('[data-daemon-row]').click()
  await page.getByTestId('connect-failure').waitFor({ timeout: 15000 })
  assert.equal(await page.getByTestId('connect-failure').getAttribute('data-status'), 'offline')
  assert.match(await page.getByTestId('connect-failure').innerText(), /Daemon B/)
  shots.push(await shot(page, 'daemons-desktop-failed'))
  await page.getByTestId('connect-back').click()
  await connectedTo(page, hostname())
  assert.equal(await activeFile(page), fileA)
  await waitBeforeDeadline(async () => (await input(page).inputValue()) === 'UNSENT_ON_A', 5000, 'A’s draft after coming back')

  // ---- a reload stays on A, without the token anywhere on the page ----
  await page.reload()
  await connectedTo(page, hostname())
  assert.equal(await activeFile(page), fileA)
  assert.deepEqual(await hosts.allTextContents(), [])
  await userMessage(page, 'HELLO_FROM_A').waitFor({ timeout: 10000 })
  const text = await page.evaluate(() => document.body.innerText + document.body.innerHTML)
  assert.ok(!text.includes(env.token) && !text.includes(b.token), 'a token is on the page')
  const local = await page.evaluate(() => JSON.stringify({ ...localStorage }))
  assert.ok(!local.includes(env.token) && !local.includes(b.token), 'a master token reached localStorage')
  assert.match(local, /Daemon B/)

  // ---- phone: the switcher fills the width below the toolbar ----
  await page.setViewportSize({ width: 390, height: 844 })
  await page.getByTestId('show-sidebar').click()
  await page.waitForFunction(() => {
    const drawer = document.querySelector('aside[aria-hidden="false"]')?.getBoundingClientRect()
    return drawer?.width > 0 && drawer.left >= 0 && drawer.right <= innerWidth
  }, null, { timeout: 5000 })
  await openSwitcher(page)
  const box = await page.getByTestId('daemon-panel').boundingBox()
  const trigger = await page.getByTestId('daemon-button').boundingBox()
  assert.ok(box.width >= 360, 'phone switcher width ' + box.width)
  assert.ok(box.y >= trigger.y + trigger.height, 'switcher opens below the daemon button')
  shots.push(await shot(page, 'daemons-phone-light'))
  await page.emulateMedia({ colorScheme: 'dark' })
  if (env.shots) await page.waitForTimeout(150)
  shots.push(await shot(page, 'daemons-phone-dark'))

  assert.deepEqual(
    errors.filter((e) => !/WebSocket|ERR_CONNECTION_REFUSED|net::/.test(e)),
    [],
  )
  console.log('screenshots', shots.join(' '))
})
