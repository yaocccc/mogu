// Smoke test of the minimal loop: connect, send, stream, abort, reload.
import { after, before, test } from 'node:test'
import assert from 'node:assert/strict'
import { env, launch, open, send, serve, shot } from './helpers.mjs'

let server
let browser

before(async () => {
  server = await serve()
  browser = await launch()
})

after(async () => {
  await browser?.close()
  await server?.close()
})

test('connect, send, abort, and a reload starts on the New session', async () => {
  const { context, page, errors } = await open(browser, server.base)
  // The token fragment is removed at once and only kept for this browser tab.
  assert.ok(!page.url().includes('token'), 'token left in the address: ' + page.url())
  const storage = await page.evaluate(() => ({ local: JSON.stringify(localStorage), session: JSON.stringify(sessionStorage) }))
  assert.ok(!storage.local.includes(env.token), 'token in localStorage without "remember"')
  assert.ok(storage.session.length > 2, 'token not kept for the tab')

  await page.getByTestId('home').waitFor()
  await send(page, 'hi')
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  assert.ok(await page.locator('[data-role="user"]', { hasText: 'hi' }).first().isVisible())

  await send(page, '/mogu-slow')
  await page.getByTestId('stop').waitFor({ timeout: 10000 })
  await page.getByText('slow3').first().waitFor({ timeout: 10000 })
  // The run state is above the composer, outside the scrolling transcript.
  const working = page.getByTestId('working')
  assert.equal(await working.getAttribute('data-state'), 'spin')
  assert.ok(await working.evaluate((el) => !el.closest('[data-testid="transcript"]')), 'the run state scrolls with the messages')
  await shot(page, 'smoke-desktop-working')
  await page.getByTestId('stop').click()
  await page.getByTestId('stop').waitFor({ state: 'hidden', timeout: 10000 })
  await page.waitForTimeout(500)
  assert.equal(await page.getByText('SLOW_DONE').count(), 0, 'the run was not aborted')
  const desktop = await shot(page, 'smoke-desktop')

  // A reload starts on the New session (the Active list is memory only); the
  // session is one click away in RECENTS.
  await page.reload()
  await page.getByTestId('home').waitFor({ timeout: 15000 })
  assert.equal(await page.locator('[data-testid="active-entry"][data-active="true"]').count(), 0, 'background sessions do not take focus')
  await page.getByTestId('history-row').first().getByTestId('session-entry').click()
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  assert.ok(await page.getByText('/mogu-slow').first().isVisible(), 'the session did not load')
  assert.ok(!page.url().includes('token'))
  assert.deepEqual(errors, [])
  console.log('screenshot', desktop)
  await context.close()
})

test('phone layout', async () => {
  const { context, page, errors } = await open(browser, server.base, { width: 390, height: 844 })
  await page.getByTestId('home').waitFor()
  const home = await shot(page, 'smoke-mobile-home')
  await page.getByRole('button', { name: /sidebar|侧栏/ }).click()
  await page.getByTestId('new-session').waitFor()
  await page.waitForTimeout(300)
  const drawer = await shot(page, 'smoke-mobile-drawer')
  assert.deepEqual(errors, [])
  console.log('screenshots', home, drawer)
  await context.close()
})
