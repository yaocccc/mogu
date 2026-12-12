// Several daemons in one page, against two sandbox mogud (fake Pi): add a
// second daemon from the switcher, run something there, switch back and see
// it running in the list, start each daemon on its New session with an empty
// Active list (drafts kept per daemon), see a stopped daemon as offline, and
// stay on the last daemon after a reload.
import { test, after } from 'node:test'
import assert from 'node:assert/strict'
import { env, launch, open, pairForm, send, serve, shot, startDaemon } from './helpers.mjs'

const browser = await launch()
const server = await serve()
const b = await startDaemon('b')
assert.notEqual(b.token, env.token, 'the second daemon has its own token')
after(async () => {
  await b.stop()
  await browser.close()
  await server.close()
})

const input = (page) => page.getByTestId('composer-input')
const userMessage = (page, text) => page.locator('[data-role="user"]', { hasText: text })
const row = (page, name) => page.getByTestId('daemon-row').filter({ hasText: name })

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

async function until(fn, ms, what) {
  const end = Date.now() + ms
  while (Date.now() < end) {
    if (await fn()) return
    await new Promise((r) => setTimeout(r, 100))
  }
  throw new Error('timed out waiting for ' + what)
}

/** connectedTo waits until the footer names the daemon and the composer is back. */
async function connectedTo(page, name) {
  await page.locator('[data-testid="daemon-button"][data-state="open"]').waitFor({ timeout: 15000 })
  await until(async () => (await page.getByTestId('daemon-name').innerText()).trim() === name, 10000, 'daemon ' + name)
  await input(page).waitFor({ timeout: 10000 })
}

async function openSwitcher(page) {
  await page.getByTestId('daemon-button').click()
  await page.getByTestId('daemon-panel').waitFor({ timeout: 3000 })
}

async function project(page) {
  // A sandbox daemon without a project for its directory asks for one first.
  await page.waitForFunction(() => document.querySelector('[data-testid="project-setup"],[data-testid="project-button"]'))
  if (await page.getByTestId('project-setup').isVisible()) {
    await page.getByTestId('project-setup').click()
    await page.getByTestId('project-form').waitFor()
    await page.getByTestId('project-save').click()
    await page.getByTestId('project-form').waitFor({ state: 'detached' })
  }
  await page.getByTestId('project-button').waitFor()
}

test('switch between two daemons, each with its own sessions and drafts', async () => {
  // Rows are titled with their session file (the fake Pi's sessions all share a first message).
  const openRecent = async (page, file) => {
    const row = page.getByTestId('history-row').filter({ has: page.locator(`[data-testid="session-entry"][title="${file}"]`) })
    await page.getByTestId('history-row').first().waitFor({ timeout: 10000 })
    if (!(await row.count()) && (await page.getByTestId('recent-more').count())) await page.getByTestId('recent-more').click()
    await row.waitFor({ timeout: 10000 })
    await row.getByTestId('session-entry').click()
  }
  const activeFile = async (page) => {
    const entry = page.locator('[data-testid="active-entry"][data-active="true"]')
    await entry.waitFor({ timeout: 15000 })
    await until(async () => ((await entry.getAttribute('title')) ?? '').endsWith('.jsonl'), 15000, 'the session file')
    return entry.getAttribute('title')
  }
  const freshStart = async (page) => {
    await until(async () => (await page.getByTestId('new-session').getAttribute('data-active')) === 'true', 10000, 'the New session')
    assert.equal(await page.locator('[data-testid="active-entry"][data-active="true"]').count(), 0, 'background sessions do not take focus')
  }
  const shots = []
  const { context, page, errors } = await open(browser, server.base, { width: 1440, height: 900 }, { daemons: [b.url] })
  await project(page)
  await connectedTo(page, 'localhost')

  // ---- daemon A: a message, then an unsent draft ----
  await send(page, 'HELLO_FROM_A')
  await page.getByText('Fixture prompt completed').last().waitFor({ timeout: 15000 })
  const fileA = await activeFile(page)
  await input(page).fill('UNSENT_ON_A')

  // ---- add daemon B from the switcher: paired (PIN, check code approved on its host), saved, then connected ----
  await openSwitcher(page)
  await assertListRoom(page)
  shots.push(await shot(page, 'daemons-desktop-one'))
  await page.getByTestId('daemon-add').click()
  await page.getByTestId('connect-url').fill(b.url)
  await pairForm(page, b)
  await page.getByTestId('pair-connect').click()
  await connectedTo(page, 'localhost:' + new URL(b.url).port)
  // Name it in the switcher (a name of its own).
  await openSwitcher(page)
  await row(page, 'localhost:' + new URL(b.url).port).getByTestId('daemon-edit').click()
  await page.getByTestId('connect-name').fill('Daemon B')
  await page.getByTestId('connect-submit').click()
  await page.keyboard.press('Escape')
  await connectedTo(page, 'Daemon B')
  await project(page)
  assert.notEqual(await input(page).inputValue(), 'UNSENT_ON_A', 'A’s draft does not follow to B')
  await assert.rejects(userMessage(page, 'HELLO_FROM_A').waitFor({ timeout: 500 }))

  // ---- B: a question that waits, and a run that works for a few seconds ----
  await send(page, '/mogu-select')
  await page.getByTestId('inline-dialogs').waitFor({ timeout: 10000 })
  await page.getByTestId('new-session').click()
  await send(page, '/mogu-slow')
  await page.getByText('slow0').waitFor({ timeout: 10000 })
  const fileB = await activeFile(page)

  // ---- back to A: the New session, live sessions opened in the background; the draft waits on its session; the list shows B busy ----
  await openSwitcher(page)
  await row(page, 'localhost').locator('[data-daemon-row]').click()
  await connectedTo(page, 'localhost')
  await freshStart(page)
  await openRecent(page, fileA)
  await userMessage(page, 'HELLO_FROM_A').waitFor({ timeout: 10000 })
  await until(async () => (await input(page).inputValue()) === 'UNSENT_ON_A', 5000, 'A’s draft')
  await openSwitcher(page)
  const rowB = row(page, 'Daemon B')
  await until(async () => (await rowB.getAttribute('data-status')) === 'online', 3000, 'B online')
  assert.match(await rowB.getByTestId('daemon-row-working').innerText(), /1/)
  assert.match(await rowB.getByTestId('daemon-row-waiting').innerText(), /\? 1/)
  assert.equal(await row(page, 'localhost').getAttribute('data-current'), 'true')
  await assertListRoom(page)
  shots.push(await shot(page, 'daemons-desktop-light'))
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.waitForTimeout(150)
  shots.push(await shot(page, 'daemons-desktop-dark'))
  await page.emulateMedia({ colorScheme: 'light' })

  // ---- to B again: its sessions are in RECENTS ----
  await rowB.locator('[data-daemon-row]').click()
  await connectedTo(page, 'Daemon B')
  await freshStart(page)
  await openRecent(page, fileB)
  await userMessage(page, '/mogu-slow').waitFor({ timeout: 10000 })
  assert.ok((await page.getByTestId('history').innerText()).length > 0)

  // ---- back to A, then B stops: the list says so ----
  await openSwitcher(page)
  await row(page, 'localhost').locator('[data-daemon-row]').click()
  await connectedTo(page, 'localhost')
  await b.stop()
  await openSwitcher(page)
  await until(async () => (await rowB.getAttribute('data-status')) === 'offline', 8000, 'B offline')
  shots.push(await shot(page, 'daemons-desktop-offline'))

  // ---- switching to the stopped daemon fails; "Back to localhost" returns ----
  await rowB.locator('[data-daemon-row]').click()
  await page.getByTestId('connect-failure').waitFor({ timeout: 15000 })
  assert.equal(await page.getByTestId('connect-failure').getAttribute('data-status'), 'offline')
  assert.match(await page.getByTestId('connect-failure').innerText(), /Daemon B/)
  shots.push(await shot(page, 'daemons-desktop-failed'))
  await page.getByTestId('connect-back').click()
  await connectedTo(page, 'localhost')
  await openRecent(page, fileA)
  await until(async () => (await input(page).inputValue()) === 'UNSENT_ON_A', 5000, 'A’s draft after coming back')

  // ---- a reload stays on A, without the token anywhere on the page ----
  await page.reload()
  await connectedTo(page, 'localhost')
  await freshStart(page)
  await openRecent(page, fileA)
  await userMessage(page, 'HELLO_FROM_A').waitFor({ timeout: 10000 })
  const text = await page.evaluate(() => document.body.innerText + document.body.innerHTML)
  assert.ok(!text.includes(env.token) && !text.includes(b.token), 'a token is on the page')
  const local = await page.evaluate(() => JSON.stringify({ ...localStorage }))
  assert.ok(!local.includes(env.token) && !local.includes(b.token), 'a token was remembered without asking')
  assert.match(local, /Daemon B/)

  // ---- phone: the switcher fills the width above the footer ----
  await page.setViewportSize({ width: 390, height: 844 })
  await page.getByTestId('show-sidebar').click()
  await page.waitForTimeout(350)
  await openSwitcher(page)
  const box = await page.getByTestId('daemon-panel').evaluate((el) => el.getBoundingClientRect().width)
  assert.ok(box >= 360, 'phone switcher width ' + box)
  shots.push(await shot(page, 'daemons-phone-light'))
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.waitForTimeout(150)
  shots.push(await shot(page, 'daemons-phone-dark'))

  assert.deepEqual(
    errors.filter((e) => !/WebSocket|ERR_CONNECTION_REFUSED|net::/.test(e)),
    [],
  )
  console.log('screenshots', shots.join(' '))
  await context.close()
})
