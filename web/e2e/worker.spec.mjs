// Details pane, Worker task conversations and "Fork from here", against the
// fake Pi. Run with the Worker bridge on:
//
//   MOGU_TEST_BRIDGE=worker bash scripts/e2e.sh e2e/worker.spec.mjs
import { after, before, test } from 'node:test'
import assert from 'node:assert/strict'
import { launch, open, send, serve, shot } from './helpers.mjs'

let server
let browser

before(async () => {
  if (process.env.MOGU_TEST_BRIDGE !== 'worker') throw new Error('run with MOGU_TEST_BRIDGE=worker')
  server = await serve()
  browser = await launch()
})

after(async () => {
  await browser?.close()
  await server?.close()
})

const inspector = (page) => page.getByTestId('inspector')

/**
 * pinWorker opens the last Worker card by hand. Cards open by themselves
 * only while their batch runs and fold a few seconds after; a choice of the
 * user is kept, so the task rows stay put for the rest of the test.
 */
async function pinWorker(page) {
  const card = page.getByTestId('worker-card').last()
  await card.waitFor({ timeout: 15000 })
  const toggle = card.getByTestId('worker-toggle')
  await toggle.click()
  if ((await card.getAttribute('data-open')) !== 'true') await toggle.click()
  return card
}

test('a Worker task conversation grows live to completed, read-only', async () => {
  const reads = []
  const { context, page, errors } = await open(browser, server.base, undefined, { onSocket(ws) {
    const ids = new Set()
    ws.on('framesent', e => { const f=JSON.parse(e.payload); if (f.method === 'session.workerTranscript') ids.add(f.id) })
    ws.on('framereceived', e => { const f=JSON.parse(e.payload); if (ids.delete(f.id)) reads.push(f.error?.reason || f.error?.code || 'ok') })
  } })
  await page.getByTestId('home').waitFor()
  await send(page, '/mogu-worker')
  const row = page.getByTestId('worker-task').first()
  // While the batch runs, its card is open by itself.
  await row.waitFor({ timeout: 15000 })
  assert.equal(await page.getByTestId('worker-card').last().getAttribute('data-open'), 'true')
  await pinWorker(page)
  // Leave a draft: the pane must not touch it.
  await page.getByTestId('composer-input').fill('draft stays')
  await row.click()
  const pane = inspector(page)
  await pane.waitFor()
  assert.match(await page.getByTestId('inspector-title').innerText(), /Port worker cards/)
  await pane.getByText('WORKER_CHILD_PROMPT 1').waitFor({ timeout: 10000 }).catch(async err => {
    throw new Error(`Expected the live child transcript; native bridge reads: ${JSON.stringify(reads)}; pane: ${(await pane.innerText()).slice(0, 100)}`, {cause:err})
  })
  // While the task runs the page is live and grows.
  const seen = new Set()
  for (let i = 0; i < 100; i++) {
    seen.add(await page.getByTestId('worker-status').innerText())
    if ((await pane.getByText('WORKER_CHILD_DONE 1').count()) > 0) break
    await page.waitForTimeout(100)
  }
  assert.ok([...seen].some((s) => /^(Live|实时) · /.test(s)), 'never live: ' + [...seen].join(' | '))
  // Inherited parent history is never shown.
  assert.equal(await pane.getByText('INHERITED_PARENT_MARKER').count(), 0)
  await pane.getByText('WORKER_CHILD_DONE 1').waitFor({ timeout: 15000 })
  await page.locator('[data-testid="worker-page"][data-ended="true"]').waitFor({ timeout: 10000 })
  const status = await page.getByTestId('worker-status').innerText()
  assert.match(status, /(Read-only|只读) · completed · fixture-worker/)
  assert.equal(await pane.locator('[data-testid="composer-input"]').count(), 0, 'the recording must be read-only')
  await page.getByText('worker fixture done').first().waitFor({ timeout: 10000 })
  const desktop = await shot(page, 'worker-desktop-task')

  // The text can be selected and copied.
  const selected = await pane.evaluate((el) => {
    const range = document.createRange()
    range.selectNodeContents(el)
    const sel = window.getSelection()
    sel.removeAllRanges()
    sel.addRange(range)
    return sel.toString()
  })
  assert.ok(selected.includes('WORKER_CHILD_DONE 1'))

  // Esc closes the pane; the draft is as it was.
  await page.locator('body').click({ position: { x: 5, y: 5 } }).catch(() => {})
  await page.keyboard.press('Escape')
  await pane.waitFor({ state: 'hidden' })
  assert.equal(await page.getByTestId('composer-input').inputValue(), 'draft stays')

  // The second task's recording is complete from the start.
  await page.getByTestId('worker-task').nth(1).click()
  await inspector(page).getByText('WORKER_CHILD_DONE 2').waitFor({ timeout: 10000 })
  await page.getByTestId('inspector-close').click()
  assert.deepEqual(errors, [])
  console.log('screenshot', desktop)
  await context.close()
})

test('unreadable recordings fall back to the brief or keep what was read', async () => {
  const { context, page, errors } = await open(browser, server.base)
  await page.getByTestId('home').waitFor()
  await send(page, '/mogu-worker-broken')
  await page.getByText('worker fixture done').first().waitFor({ timeout: 15000 })
  await pinWorker(page)
  const rows = page.getByTestId('worker-task')
  await rows.nth(4).waitFor({ timeout: 15000 })

  // Missing: the brief page with the task's own data.
  await rows.nth(0).click()
  const brief = inspector(page).getByTestId('worker-brief')
  await brief.waitFor({ timeout: 10000 })
  assert.match(await brief.innerText(), /(missing or was cleaned up|不存在或已清理)/)
  assert.match(await brief.innerText(), /Missing recording/)
  const missing = await shot(page, 'worker-desktop-missing')

  // Incomplete: the conversation is kept, marked, with the original error.
  await rows.nth(1).click()
  const note = inspector(page).getByTestId('worker-incomplete')
  await note.waitFor({ timeout: 10000 })
  assert.match(await note.innerText(), /WORKER_CHILD_CRASHED/)
  await inspector(page).getByText('WORKER_CHILD_READING').waitFor()
  assert.match(await page.getByTestId('worker-status').innerText(), /(Incomplete recording|记录不完整)/)
  const incomplete = await shot(page, 'worker-desktop-incomplete')

  // No recording and an invalid one: brief pages too.
  await rows.nth(2).click()
  await inspector(page).getByTestId('worker-brief').waitFor({ timeout: 10000 })
  await rows.nth(3).click()
  await inspector(page).getByTestId('worker-brief').waitFor({ timeout: 10000 })
  assert.match(await inspector(page).getByTestId('worker-reason').innerText(), /(invalid|无效)/)
  // The session itself is still there.
  await page.getByText('worker fixture done').first().waitFor()
  assert.deepEqual(errors, [])
  console.log('screenshots', missing, incomplete)
  await context.close()
})

test('tool details open in the pane and close with Esc', async () => {
  const { context, page, errors } = await open(browser, server.base)
  await page.getByTestId('home').waitFor()
  await send(page, '/mogu-big')
  // /mogu-big ends with a single bash call (earlier calls sit in folded groups).
  const bash = page.locator('[data-testid="tool-card"][data-tool="bash"]').filter({ hasText: 'fixture-big-output' })
  await bash.last().waitFor({ timeout: 15000 })
  await bash.last().getByTestId('tool-view').click()
  const pane = inspector(page)
  await pane.getByTestId('tool-detail').waitFor({ timeout: 10000 })
  const big = await shot(page, 'worker-desktop-big')
  const body = await pane.innerText()
  assert.match(body, /BIG_LINE_1\b/, body.slice(0, 400))
  assert.match(body, /BIG_LINE_300/)
  await page.keyboard.press('Escape')
  await pane.waitFor({ state: 'hidden' })
  assert.deepEqual(errors, [])
  console.log('screenshot', big)
  await context.close()
})

test('fork from a turn opens a new tab and keeps the source', async () => {
  const { context, page, errors } = await open(browser, server.base)
  await page.getByTestId('home').waitFor()
  await send(page, 'FORK_FIRST_TURN')
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  await send(page, 'FORK_SECOND_TURN')
  await page.locator('[data-role="user"]', { hasText: 'FORK_SECOND_TURN' }).waitFor({ timeout: 15000 })
  await page.waitForFunction(() => document.querySelectorAll('[data-role="user"]').length >= 2)
  await page.waitForTimeout(800)
  await page.getByTestId('composer-input').fill('source draft')
  // The viewed session's entry in ACTIVE carries its file as the title.
  const viewed = '[data-testid="active-entry"][data-active="true"]'
  await page.waitForFunction((sel) => !!document.querySelector(sel)?.getAttribute('title'), viewed, { timeout: 10000 })
  const sourceFile = await page.locator(viewed).getAttribute('title')

  // /fork lists the turns, newest first.
  await page.getByTestId('composer-input').fill('/fork')
  await page.getByTestId('composer-input').press('Enter')
  const choice = page.getByTestId('fork-choice')
  await choice.first().waitFor({ timeout: 5000 })
  assert.match(await choice.first().innerText(), /FORK_SECOND_TURN/)
  const picker = await shot(page, 'worker-desktop-fork-picker')
  await page.keyboard.press('Escape')
  await choice.first().waitFor({ state: 'hidden' })
  await page.getByTestId('composer-input').fill('source draft')

  // The hover action on the first turn.
  const first = page.locator('[data-role="user"]', { hasText: 'FORK_FIRST_TURN' })
  await first.hover()
  await first.locator('[data-action="fork"]').click()
  // The fork is viewed at once, listed under its source.
  await page.waitForFunction(([sel, src]) => document.querySelector(sel)?.getAttribute('title') !== src, [viewed, sourceFile], { timeout: 10000 })
  const main = page.getByTestId('transcript')
  await main.getByText('FORK_FIRST_TURN').waitFor({ timeout: 10000 })
  await page.waitForTimeout(500)
  assert.equal(await main.getByText('FORK_SECOND_TURN').count(), 0, 'the fork must stop before the next turn')
  assert.equal(await page.getByTestId('composer-input').inputValue(), '', 'the fork has no draft')
  const forked = await shot(page, 'worker-desktop-forked')

  // The source session is unchanged: its turns and its draft.
  await page.locator(`[data-testid="session-entry"][title="${sourceFile}"]`).click()
  await main.getByText('FORK_SECOND_TURN').waitFor({ timeout: 10000 })
  assert.equal(await page.getByTestId('composer-input').inputValue(), 'source draft')
  assert.deepEqual(errors, [])
  console.log('screenshots', picker, forked)
  await context.close()
})

test('phone: the pane covers the screen', async () => {
  const { context, page, errors } = await open(browser, server.base, { width: 390, height: 844 })
  await page.getByTestId('home').waitFor()
  await send(page, '/mogu-worker')
  const row = page.getByTestId('worker-task').first()
  await row.waitFor({ timeout: 15000 })
  await pinWorker(page)
  const card = await shot(page, 'worker-mobile-card')
  await row.click()
  await inspector(page).getByText('WORKER_CHILD_DONE 1').waitFor({ timeout: 15000 })
  const box = await inspector(page).boundingBox()
  assert.ok(box && box.width >= 380, 'the pane should cover the phone screen')
  const pane = await shot(page, 'worker-mobile-task')
  await page.getByTestId('inspector-close').click()
  await inspector(page).waitFor({ state: 'hidden' })
  assert.deepEqual(errors, [])
  console.log('screenshots', card, pane)
  await context.close()
})

test('dark theme', async () => {
  const { context, page, errors } = await open(browser, server.base, { width: 1440, height: 900 }, { colorScheme: 'dark' })
  await page.getByTestId('home').waitFor()
  await send(page, '/mogu-worker-broken')
  await page.getByText('worker fixture done').first().waitFor({ timeout: 15000 })
  await pinWorker(page)
  await page.getByTestId('worker-task').nth(1).waitFor({ timeout: 15000 })
  await page.getByTestId('worker-task').nth(1).click()
  await inspector(page).getByTestId('worker-incomplete').waitFor({ timeout: 10000 })
  const dark = await shot(page, 'worker-desktop-dark')
  assert.deepEqual(errors, [])
  console.log('screenshot', dark)
  await context.close()
})
