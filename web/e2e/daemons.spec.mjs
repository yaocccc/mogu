// Several daemons in one page, against two sandbox mogud (fake Pi): add a
// second daemon from the switcher, run something there, switch back and see
// it running in the list, get each daemon's own tabs and drafts back, see a
// stopped daemon as offline, and stay on the last daemon after a reload.
import { test, after } from 'node:test'
import assert from 'node:assert/strict'
import { env, launch, open, send, serve, shot, startDaemon } from './helpers.mjs'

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

test('switch between two daemons, each with its own tabs and drafts', async () => {
  const shots = []
  const { context, page, errors } = await open(browser, server.base, { width: 1440, height: 900 }, { daemons: [b.url] })
  await project(page)
  await connectedTo(page, 'localhost')

  // ---- daemon A: a message, then an unsent draft ----
  await send(page, 'HELLO_FROM_A')
  await page.getByText('Fixture prompt completed').last().waitFor({ timeout: 15000 })
  await input(page).fill('UNSENT_ON_A')

  // ---- add daemon B from the switcher; it is tested, saved and connected ----
  await openSwitcher(page)
  shots.push(await shot(page, 'daemons-desktop-one'))
  await page.getByTestId('daemon-add').click()
  await page.getByTestId('connect-url').fill(b.url)
  await page.getByTestId('connect-token').fill(b.token)
  await page.getByTestId('connect-name').fill('Daemon B')
  await page.getByTestId('connect-submit').click()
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

  // ---- back to A: its tab and draft come back; the list shows B busy ----
  await openSwitcher(page)
  await row(page, 'localhost').locator('[data-daemon-row]').click()
  await connectedTo(page, 'localhost')
  await userMessage(page, 'HELLO_FROM_A').waitFor({ timeout: 10000 })
  await until(async () => (await input(page).inputValue()) === 'UNSENT_ON_A', 5000, 'A’s draft')
  await openSwitcher(page)
  const rowB = row(page, 'Daemon B')
  await until(async () => (await rowB.getAttribute('data-status')) === 'online', 3000, 'B online')
  assert.match(await rowB.getByTestId('daemon-row-working').innerText(), /1/)
  assert.match(await rowB.getByTestId('daemon-row-waiting').innerText(), /\? 1/)
  assert.equal(await row(page, 'localhost').getAttribute('data-current'), 'true')
  shots.push(await shot(page, 'daemons-desktop-light'))
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.waitForTimeout(150)
  shots.push(await shot(page, 'daemons-desktop-dark'))
  await page.emulateMedia({ colorScheme: 'light' })

  // ---- to B again: its tabs are restored ----
  await rowB.locator('[data-daemon-row]').click()
  await connectedTo(page, 'Daemon B')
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
  await until(async () => (await input(page).inputValue()) === 'UNSENT_ON_A', 5000, 'A’s draft after coming back')

  // ---- a reload stays on A, without the token anywhere on the page ----
  await page.reload()
  await connectedTo(page, 'localhost')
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
