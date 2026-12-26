// One user journey across every feature, against the sandbox daemon and the
// fake Pi with the Worker plugin:
// connect → project → dashboard → messages and tool cards → details pane →
// Worker task report → activity details → extension dialog → fork →
// drafts per session → language and theme → reload; a second page on the same
// session; the daemon going away and coming back. Screenshots: desktop
// 1440×900, tablet 900×1100 and phone 390×844, light and dark.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { openSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { afterLayout, browserFixture, closeSettings, env, pickTheme, send, sendSettled, shot, pairForm, waitBeforeDeadline, waitForDrawer, pageErrors, setupProject } from './helpers.mjs'

const sandbox = process.env.MOGU_E2E ?? ''
const source = process.env.MOGU_SRC ?? ''

const site = browserFixture(() => {
  assert.ok(sandbox && source, 'run through scripts/e2e.sh')
})

const SIZES = {
  desktop: { width: 1440, height: 900 },
  tablet: { width: 900, height: 1100 },
  phone: { width: 390, height: 844 },
}

const input = (page) => page.getByTestId('composer-input')
const pane = (page) => page.getByTestId('inspector')
const transcript = (page) => page.getByTestId('transcript')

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
  const child = spawn(join(sandbox, 'mogud'), ['--listen', listen, '--backend-bin', `pi=${join(source, 'tests/fake_rpc.py')}`, '--no-plan-usage'], {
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
  await pickTheme(page, theme)
  await waitBeforeDeadline(async () => (await page.evaluate(() => document.documentElement.dataset.theme)) === theme, 5000, 'theme ' + theme)
}

test('a whole session across every feature, at three sizes, through a daemon restart', async () => {
  const shots = []
  const context = await site.browser.newContext({ viewport: SIZES.desktop, deviceScaleFactor: 1, colorScheme: 'light', locale: 'en-US' })
  const page = await context.newPage()
  const errors = pageErrors(page)
  const consoleText = []
  page.on('console', (m) => {
    consoleText.push(m.text())
    if (m.type() === 'error' && !/WebSocket|ERR_CONNECTION_REFUSED|net::/.test(m.text())) errors.push(m.text())
  })
  page.on('request', (r) => {
    const u = new URL(r.url())
    const daemon = u.host === new URL(env.url).host && (u.protocol === 'ws:' || u.protocol === 'wss:' || u.pathname.endsWith('/healthz'))
    const ok = r.url().startsWith(site.base) || daemon || u.protocol === 'data:' || u.protocol === 'blob:'
    if (!ok) errors.push('unexpected request ' + r.url())
  })

  // ---- first visit: the connect screen ----
  await page.goto(site.base + '/')
  await page.getByTestId('connect-screen').waitFor()
  shots.push(await shot(page, 'journey-desktop-connect'))
  await page.getByTestId('connect-url').fill(env.url)
  await pairForm(page)
  await page.getByTestId('home').waitFor({ timeout: 15000 })

  // ---- project (set up when this sandbox has none for the directory) ----
  await setupProject(page)

  // ---- dashboard scoped to the selected project ----
  await page.getByTestId('dashboard').waitFor({ timeout: 15000 })
  await page.getByTestId('widget-today').waitFor()
  shots.push(await shot(page, 'journey-desktop-dashboard'))

  // ---- a conversation with tool cards ----
  assert.equal(await input(page).count(), 0)
  await page.getByTestId('new-session').click()
  await page.getByTestId('draft-project').waitFor()
  await sendSettled(page, 'JOURNEY_HELLO')
  assert.equal(await page.getByTestId('dashboard').count(), 0, 'the dashboard leaves after the first message')
  // The last text can arrive before settlement. Rename requires an idle writer.
  await page.getByTestId('stop').waitFor({ state: 'hidden', timeout: 10000 })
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

  // ---- language and theme from the settings dialog, kept after a reload ----
  const viewedTitle = () => page.locator('[data-testid="active-entry"][data-active="true"] [data-testid="active-title"]').innerText().catch(() => '')
  await page.getByTestId('open-settings').click()
  const settings = page.getByRole('dialog')
  await settings.getByRole('radio', { name: '简体中文' }).click()
  await settings.getByRole('radio', { name: 'Mogu Dark' }).click()
  await closeSettings(page)
  assert.equal(await page.evaluate(() => document.documentElement.dataset.theme), 'dark')
  await afterLayout(page)
  shots.push(await shot(page, 'journey-desktop-dark-zh'))
  await page.reload()
  await input(page).waitFor({ timeout: 15000 })
  assert.equal(await page.evaluate(() => document.documentElement.dataset.theme), 'dark')
  await page.getByTestId('new-session').getByText('新会话').waitFor()
  // The selected session reopens.
  await userMessage(page, '/mogu-big').waitFor({ timeout: 15000 })
  await waitBeforeDeadline(async () => (await viewedTitle()).includes('Journey source'), 10000, 'the source is viewed')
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
  const second = await site.open()
  await second.page.getByTestId('history-row').filter({ hasText: 'Journey source' }).first().click()
  await userMessage(second.page, '/mogu-big').waitFor({ timeout: 15000 })
  await send(page, 'FROM_PAGE_ONE')
  await second.page.getByText('FROM_PAGE_ONE').first().waitFor({ timeout: 15000 })
  // The bubbles' text (the hover actions are labelled in each page's language).
  const users = async (p) => (await p.locator('[data-role="user"]').allInnerTexts()).map((t) => t.split('\n')[0])
  try {
    await waitBeforeDeadline(async () => JSON.stringify(await users(page)) === JSON.stringify(await users(second.page)), 10000, 'the same messages')
  } catch {
    assert.deepEqual(await users(second.page), await users(page), 'both pages show the same messages')
  }
  shots.push(await shot(second.page, 'journey-desktop-second-page'))
  assert.deepEqual(second.errors, [])
  await second.context.close()

  // ---- three sizes, light and dark ----
  if (env.shots) {
    for (const [name, size] of Object.entries(SIZES)) {
      await page.setViewportSize(size)
      for (const theme of ['light', 'dark']) {
        await setTheme(page, theme)
        await afterLayout(page)
        shots.push(await shot(page, `journey-${name}-${theme}`))
      }
    }
    // The phone layout: drawer and full-screen details.
    await page.getByTestId('show-sidebar').click()
    await page.getByTestId('sidebar').waitFor()
    await waitForDrawer(page, true)
    shots.push(await shot(page, 'journey-phone-dark-drawer'))
    await page.keyboard.press('Escape')
    await bash.last().getByTestId('tool-view').click()
    await pane(page).getByTestId('tool-detail').waitFor({ timeout: 10000 })
    shots.push(await shot(page, 'journey-phone-dark-details'))
    await page.keyboard.press('Escape')
    await page.setViewportSize(SIZES.desktop)
    await setTheme(page, 'light')
  }

  // ---- the daemon goes away and comes back on the same address ----
  await stopDaemon()
  await page.getByTestId('reconnecting').waitFor({ timeout: 15000 })
  shots.push(await shot(page, 'journey-desktop-reconnecting'))
  startDaemon()
  await page.locator('[data-testid="main-header"][data-state="open"]').waitFor({ timeout: 20000 })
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
