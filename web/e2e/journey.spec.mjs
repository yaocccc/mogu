// One user journey across every feature, against the sandbox daemon and the
// fake Pi (scripts/e2e.sh runs it with the Worker bridge):
// connect → project → dashboard → messages and tool cards → details pane →
// Worker task conversation → nested tool details → extension dialog → fork →
// drafts per session → language and theme → reload; a second page on the same
// session; the daemon going away and coming back. Screenshots: desktop
// 1440×900, tablet 900×1100 and phone 390×844, light and dark.
import { after, before, test } from 'node:test'
import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { openSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { closeSettings, env, launch, open, send, serve, shot, pairForm } from './helpers.mjs'

const sandbox = process.env.MOGU_E2E ?? ''
const source = process.env.MOGU_SRC ?? ''

let server
let browser

before(async () => {
  assert.ok(sandbox && source, 'run through scripts/e2e.sh')
  server = await serve()
  browser = await launch()
})

after(async () => {
  await browser?.close()
  await server?.close()
})

const SIZES = {
  desktop: { width: 1440, height: 900 },
  tablet: { width: 900, height: 1100 },
  phone: { width: 390, height: 844 },
}

const input = (page) => page.getByTestId('composer-input')
const pane = (page) => page.getByTestId('inspector')
const transcript = (page) => page.getByTestId('transcript')

async function until(fn, ms = 10000, what = 'condition') {
  const end = Date.now() + ms
  while (Date.now() < end) {
    if (await fn()) return
    await new Promise((r) => setTimeout(r, 100))
  }
  throw new Error('timed out waiting for ' + what)
}

/** restartDaemon stops the sandbox mogud and starts a new one on the same address. */
async function stopDaemon() {
  const pid = Number(process.env.MOGU_DAEMON_PID)
  assert.ok(pid > 0, 'MOGU_DAEMON_PID')
  execFileSync('python3', [join(source, 'tests/e2e-stop.py'), String(pid), sandbox, '-'])
}

function startDaemon() {
  const listen = new URL(env.url).host
  const out = openSync(join(sandbox, 'daemon2.out'), 'a')
  const err = openSync(join(sandbox, 'daemon2.err'), 'a')
  const child = spawn(join(sandbox, 'mogud'), ['--listen', listen, '--pi', join(source, 'tests/fake_rpc.py'), '--no-plan-usage'], {
    cwd: join(sandbox, 'proj'),
    detached: true,
    stdio: ['ignore', out, err],
  })
  writeFileSync(join(sandbox, 'restarted.pid'), String(child.pid), { flag: 'wx', mode: 0o600 })
  child.unref() // later specs still need it; the runner verifies it before stopping
  return child.pid
}

/** userMessage is a user bubble by its text. */
const userMessage = (page, text) => page.locator('[data-role="user"]', { hasText: text })

async function setTheme(page, theme) {
  await send(page, '/theme ' + theme)
  await until(async () => (await page.evaluate(() => document.documentElement.dataset.theme)) === theme, 5000, 'theme ' + theme)
}

test('a whole session across every feature, at three sizes, through a daemon restart', async () => {
  const shots = []
  const context = await browser.newContext({ viewport: SIZES.desktop, deviceScaleFactor: 1, colorScheme: 'light', locale: 'en-US' })
  const page = await context.newPage()
  const errors = []
  page.on('pageerror', (e) => errors.push(String(e)))
  const consoleText = []
  page.on('console', (m) => {
    consoleText.push(m.text())
    if (m.type() === 'error' && !/WebSocket|ERR_CONNECTION_REFUSED|net::/.test(m.text())) errors.push(m.text())
  })
  page.on('request', (r) => {
    const u = new URL(r.url())
    const daemon = u.host === new URL(env.url).host && (u.protocol === 'ws:' || u.protocol === 'wss:' || u.pathname.endsWith('/healthz'))
    const ok = r.url().startsWith(server.base) || daemon || u.protocol === 'data:' || u.protocol === 'blob:'
    if (!ok) errors.push('unexpected request ' + r.url())
  })

  // ---- first visit: the connect screen ----
  await page.goto(server.base + '/')
  await page.getByTestId('connect-screen').waitFor()
  shots.push(await shot(page, 'journey-desktop-connect'))
  await page.getByTestId('connect-url').fill(env.url)
  await pairForm(page, undefined, { remember: true })
  await page.getByTestId('pair-connect').click()
  await input(page).waitFor({ timeout: 15000 })

  // ---- project (set up when this sandbox has none for the directory) ----
  await page.waitForFunction(() => document.querySelector('[data-testid="project-setup"],[data-testid="project-button"]'))
  if (await page.getByTestId('project-setup').isVisible()) {
    await page.getByTestId('project-setup').click()
    await page.getByTestId('project-form').waitFor()
    await page.getByTestId('project-save').click()
    await page.getByTestId('project-form').waitFor({ state: 'detached' })
  }
  await page.getByTestId('project-button').waitFor()

  // ---- dashboard on the empty draft ----
  await page.getByTestId('dashboard').waitFor({ timeout: 15000 })
  await page.getByTestId('widget-today').waitFor()
  shots.push(await shot(page, 'journey-desktop-dashboard'))

  // ---- a conversation with tool cards ----
  await send(page, 'JOURNEY_HELLO')
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  assert.equal(await page.getByTestId('dashboard').count(), 0, 'the dashboard leaves after the first message')
  await send(page, '/name Journey source')
  await page.getByTestId('history-row').filter({ hasText: 'Journey source' }).waitFor({ timeout: 10000 })
  await send(page, '/mogu-big')
  const bash = page.locator('[data-testid="tool-card"][data-tool="bash"]').filter({ hasText: 'fixture-big-output' })
  await bash.last().waitFor({ timeout: 15000 })
  await page.getByText('bash fixture done').first().waitFor({ timeout: 15000 })

  // ---- the details pane ----
  await bash.last().getByTestId('tool-view').click()
  await pane(page).getByTestId('tool-detail').waitFor({ timeout: 10000 })
  assert.match(await pane(page).innerText(), /BIG_LINE_300/)
  shots.push(await shot(page, 'journey-desktop-details'))
  await page.keyboard.press('Escape')
  await pane(page).waitFor({ state: 'hidden' })

  // ---- a Worker task conversation and a nested tool page ----
  await send(page, '/mogu-worker')
  const task = page.getByTestId('worker-task').first()
  // Open by itself while it runs; opened by hand it stays open afterwards.
  await task.waitFor({ timeout: 15000 })
  const workerCard = page.getByTestId('worker-card').last()
  await workerCard.getByTestId('worker-toggle').click()
  if ((await workerCard.getAttribute('data-open')) !== 'true') await workerCard.getByTestId('worker-toggle').click()
  await page.getByText('worker fixture done').first().waitFor({ timeout: 15000 })
  await task.click()
  await pane(page).getByText('WORKER_CHILD_DONE 1').waitFor({ timeout: 15000 })
  const taskTitle = await page.getByTestId('inspector-title').innerText()
  const child = pane(page).locator('[data-testid="tool-card"]').first()
  await child.getByTestId('tool-view').click()
  await until(async () => (await page.getByTestId('inspector-title').innerText()) !== taskTitle, 5000, 'nested page')
  await page.getByTestId('inspector-back').waitFor()
  shots.push(await shot(page, 'journey-desktop-worker-nested'))
  await page.getByTestId('inspector-back').click()
  await pane(page).getByText('WORKER_CHILD_DONE 1').waitFor()
  assert.equal(await page.getByTestId('inspector-title').innerText(), taskTitle, 'Back returns to the task')
  shots.push(await shot(page, 'journey-desktop-worker'))
  await page.getByTestId('inspector-close').click()
  await pane(page).waitFor({ state: 'hidden' })

  // ---- an extension dialog ----
  await send(page, '/mogu-select')
  const dialog = page.getByTestId('extension-dialog')
  await dialog.getByText('Pick a fruit').waitFor({ timeout: 15000 })
  // A card at the end of the transcript, not a pop-up.
  assert.ok(await dialog.evaluate((el) => !!el.closest('[data-testid="transcript"]')), 'the dialog is not in the transcript')
  assert.equal(await page.locator('[aria-modal="true"]').count(), 0, 'a modal dialog is open')
  shots.push(await shot(page, 'journey-desktop-dialog'))
  await dialog.getByRole('option', { name: 'banana' }).click()
  await dialog.waitFor({ state: 'detached' })
  await page.getByText('ANSWER {"value": "banana"}').first().waitFor({ timeout: 10000 })

  // ---- fork from the first turn: the fork is viewed, the source untouched ----
  const entries = page.getByTestId('session-entry')
  const viewedTitle = () => page.locator('[data-testid="active-entry"][data-active="true"] [data-testid="active-title"]').innerText().catch(() => '')
  await input(page).fill('SOURCE_DRAFT')
  const hello = userMessage(page, 'JOURNEY_HELLO')
  await hello.hover()
  await hello.locator('[data-action="fork"]').click()
  await until(async () => (await viewedTitle()).includes('[1]Journey source'), 10000, 'the fork is viewed')
  await transcript(page).getByText('JOURNEY_HELLO').waitFor({ timeout: 10000 })
  await page.waitForTimeout(400)
  assert.equal(await userMessage(page, '/mogu-big').count(), 0, 'the fork stops before the next turn')
  assert.equal(await input(page).inputValue(), '', 'the fork starts without a draft')
  await input(page).fill('FORK_DRAFT')
  shots.push(await shot(page, 'journey-desktop-fork'))

  // ---- drafts stay with their sessions ----
  const source = entries.filter({ hasText: 'Journey source' }).filter({ hasNotText: '[1]' }).first()
  await source.click()
  await userMessage(page, '/mogu-big').waitFor({ timeout: 10000 })
  assert.equal(await input(page).inputValue(), 'SOURCE_DRAFT')
  await entries.filter({ hasText: '[1]Journey source' }).first().click()
  await until(async () => (await input(page).inputValue()) === 'FORK_DRAFT', 5000, 'the fork draft')
  await source.click()
  await until(async () => (await input(page).inputValue()) === 'SOURCE_DRAFT', 5000, 'the source draft')
  await input(page).fill('')

  // ---- language and theme from the settings dialog, kept after a reload ----
  await page.getByTestId('open-settings').click()
  const settings = page.getByRole('dialog')
  await settings.getByRole('radio', { name: '简体中文' }).click()
  await settings.getByRole('radio', { name: 'Mogu Dark' }).click()
  await closeSettings(page)
  assert.equal(await page.evaluate(() => document.documentElement.dataset.theme), 'dark')
  await page.waitForTimeout(350) // the settings dialog fades out
  shots.push(await shot(page, 'journey-desktop-dark-zh'))
  await page.reload()
  await input(page).waitFor({ timeout: 15000 })
  assert.equal(await page.evaluate(() => document.documentElement.dataset.theme), 'dark')
  await page.getByTestId('new-session').getByText('新会话').waitFor()
  // A reload starts on the New session; live sessions join Active in the background.
  await until(async () => (await page.getByTestId('new-session').getAttribute('data-active')) === 'true', 10000, 'the New session after a reload')
  assert.equal(await page.locator('[data-testid="active-entry"][data-active="true"]').count(), 0, 'background sessions do not take focus')
  await entries.filter({ hasText: 'Journey source' }).filter({ hasNotText: '[1]' }).first().click()
  await userMessage(page, '/mogu-big').waitFor({ timeout: 15000 })
  await until(async () => (await viewedTitle()).includes('Journey source') && !(await viewedTitle()).includes('[1]'), 10000, 'the source is viewed')
  // No tabs: nothing to open or close, on the page or in the help.
  const noTabs = /标签|\btabs\b|\b(close|open|new) tab\b|关闭会话|关闭标签/i
  assert.doesNotMatch(await page.evaluate(() => document.body.innerText), noTabs)
  assert.equal(await page.locator('[data-testid="tab-close"], [data-testid="open-dot"], [data-testid="open-tab"]').count(), 0)
  await input(page).fill('/help')
  await input(page).press('Enter')
  const help = page.getByRole('dialog')
  await help.waitFor({ timeout: 5000 })
  assert.doesNotMatch(await help.innerText(), noTabs)
  assert.doesNotMatch(await help.innerText(), /\/close\b/)
  await page.keyboard.press('Escape')
  await help.waitFor({ state: 'hidden' })

  // The token is only in this tab's sessionStorage: never in the address,
  // the page, localStorage or the console.
  assert.ok(!page.url().includes(env.token), 'token in the address')
  assert.ok(!(await page.evaluate(() => document.body.innerText)).includes(env.token), 'token in the page')
  assert.ok(!(await page.evaluate(() => JSON.stringify(localStorage))).includes(env.token), 'token in localStorage')
  assert.ok(!consoleText.some((t) => t.includes(env.token)), 'token in the console')

  // ---- a second page on the same session sees the same conversation ----
  const second = await open(browser, server.base)
  await second.page.getByTestId('history-row').filter({ hasText: 'Journey source' }).first().click()
  await userMessage(second.page, '/mogu-big').waitFor({ timeout: 15000 })
  await send(page, 'FROM_PAGE_ONE')
  await second.page.getByText('FROM_PAGE_ONE').first().waitFor({ timeout: 15000 })
  // The bubbles' text (the hover actions are labelled in each page's language).
  const users = async (p) => (await p.locator('[data-role="user"]').allInnerTexts()).map((t) => t.split('\n')[0])
  try {
    await until(async () => JSON.stringify(await users(page)) === JSON.stringify(await users(second.page)), 10000, 'the same messages')
  } catch {
    assert.deepEqual(await users(second.page), await users(page), 'both pages show the same messages')
  }
  shots.push(await shot(second.page, 'journey-desktop-second-page'))
  assert.deepEqual(second.errors, [])
  await second.context.close()

  // ---- three sizes, light and dark ----
  for (const [name, size] of Object.entries(SIZES)) {
    await page.setViewportSize(size)
    for (const theme of ['light', 'dark']) {
      await setTheme(page, theme)
      await page.waitForTimeout(150)
      shots.push(await shot(page, `journey-${name}-${theme}`))
    }
  }
  // The phone layout: drawer and full-screen details.
  await page.getByTestId('show-sidebar').click()
  await page.getByTestId('sidebar').waitFor()
  await page.waitForTimeout(350) // the drawer slides in
  shots.push(await shot(page, 'journey-phone-dark-drawer'))
  await page.keyboard.press('Escape')
  await bash.last().getByTestId('tool-view').click()
  await pane(page).getByTestId('tool-detail').waitFor({ timeout: 10000 })
  shots.push(await shot(page, 'journey-phone-dark-details'))
  await page.keyboard.press('Escape')
  await page.setViewportSize(SIZES.desktop)
  await setTheme(page, 'light')

  // ---- the daemon goes away and comes back on the same address ----
  await stopDaemon()
  await page.getByTestId('reconnecting').waitFor({ timeout: 15000 })
  shots.push(await shot(page, 'journey-desktop-reconnecting'))
  startDaemon()
  await page.locator('[data-testid="connection-dot"][data-state="open"]').waitFor({ timeout: 20000 })
  await page.getByTestId('reconnecting').waitFor({ state: 'detached', timeout: 10000 })
  // The saved session reopens from its file and keeps working.
  await userMessage(page, 'FROM_PAGE_ONE').waitFor({ timeout: 15000 })
  await send(page, 'AFTER_RESTART')
  await page.getByText('Fixture prompt completed').last().waitFor({ timeout: 15000 })
  await userMessage(page, 'AFTER_RESTART').waitFor({ timeout: 15000 })
  shots.push(await shot(page, 'journey-desktop-after-restart'))

  assert.deepEqual(errors, [])
  console.log('screenshots', shots.join(' '))
  await context.close()
})
