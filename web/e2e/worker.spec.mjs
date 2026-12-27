// Native Pi task reports, inspector navigation and "Fork from here".
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { browserFixture, installPlugins, send, sendSettled, startWorker, shot, waitForPalette } from './helpers.mjs'

const site = browserFixture(() => installPlugins(['worker']))

const inspector = (page) => page.getByTestId('inspector')
const workerCard = (page) => page.getByTestId('transcript').locator('[data-testid="tool-card"][data-tool="worker"]').last()
const task = (page, index) => workerCard(page).locator(`button[data-tool-view-key="${index}"]`)
const view = page => inspector(page).getByTestId('tool-view-page')

async function expectFocus(locator) {
  await locator.waitFor({ timeout: 5000 })
  assert.equal(await locator.evaluate(el => el === document.activeElement), true, 'focus: ' + locator)
}

/**
 * pinWorker opens the last Worker card by hand. Cards open by themselves
 * only while their batch runs and fold a few seconds after; a choice of the
 * user is kept, so the task rows stay put for the rest of the test.
 */
async function pinWorker(page) {
  const card = workerCard(page)
  await card.waitFor({ timeout: 15000 })
  assert.equal(await card.locator('[data-display-source]').innerText(), 'worker')
  const toggle = card.getByTestId('tool-toggle')
  await toggle.click()
  if ((await card.getAttribute('data-open')) !== 'true') await toggle.click()
  return card
}

test('native Pi refreshes a live task report and renders the second task in dark mode', async t => {
  const views = [], chunks = []
  const { context, page, errors } = await site.open(undefined, { onSocket(ws) {
    ws.on('framesent', ({ payload }) => {
      const { method, params } = JSON.parse(payload)
      if (method === 'session.toolView') views.push(params)
      if (method === 'session.itemChunk') chunks.push(params)
    })
  } })
  await page.getByTestId('empty-session').waitFor()
  const release = await startWorker(t, page)
  const row = task(page, 0)
  // While the batch runs, its card is open by itself.
  await row.waitFor({ timeout: 15000 })
  assert.equal(await workerCard(page).getAttribute('data-open'), 'true')
  await pinWorker(page)
  // Leave a draft: the pane must not touch it.
  await page.getByTestId('composer-input').fill('draft stays')
  await row.click()
  const pane = inspector(page)
  await view(page).getByText('Port worker cards objective', { exact: false }).waitFor({ timeout: 5000 })
  assert.equal(await pane.getAttribute('data-depth'), '1')
  assert.match(await view(page).innerText(), /Port worker cards objective/)
  assert.ok(views[0]?.target && views[0].item)
  assert.equal(chunks.length, 0)
  assert.match(await page.getByTestId('inspector-title').innerText(), /Port worker cards/)
  // Native tool updates refresh the report while it is open.
  assert.doesNotMatch(await view(page).innerText(), /WORKER_TASK_ONE_DONE/)
  release()
  await view(page).getByText('WORKER_TASK_ONE_DONE').waitFor({ timeout: 5000 })
  assert.ok(views.length > 1, 'the task did not refresh from its live state')
  assert.equal(chunks.length, 0)
  const desktop = await shot(page, 'worker-desktop-task')
  await page.keyboard.press('Escape')
  await pane.waitFor({ state: 'hidden' })
  await expectFocus(row)
  assert.equal(await page.getByTestId('composer-input').inputValue(), 'draft stays')

  // Reuse the completed native batch at the same desktop viewport.
  await page.getByText('worker fixture done').first().waitFor({ timeout: 15000 })
  await page.getByTestId('composer-input').fill('')
  await task(page, 1).click()
  await view(page).getByText('WORKER_TASK_TWO_DONE', { exact: false }).waitFor({ timeout: 5000 })
  await page.emulateMedia({ colorScheme: 'dark' })
  await waitForPalette(page, 'dark')
  await view(page).getByText('WORKER_TASK_TWO_DONE', { exact: false }).waitFor({ timeout: 5000 })
  const dark = await shot(page, 'worker-desktop-dark')
  await page.getByTestId('inspector-close').click()
  assert.deepEqual(errors, [])
  console.log('screenshots', desktop, dark)
  await context.close()
})

// Fail the first read, hold the retry and lengthen the activity for scrolling.
for (const phone of [false, true]) {
  test(`${phone ? 'phone' : 'desktop'}: slow task retry and local details`, async t => {
    const requests = [], reads = []
    const long = 'very_long_path_'.repeat(400) + '/last-file.go'
    const retry = Promise.withResolvers()
    const { context, page, errors } = await site.open({ width: phone ? 390 : 1440, height: 640 }, {
      isMobile: phone, hasTouch: phone,
      routeRPC: () => ({
        request({ method, params, id }) {
          if (method === 'session.itemChunk') reads.push(method)
          if (method !== 'session.toolView') return
          reads.push(method)
          requests.push(params)
          if (requests.length === 1) return { id, error: { code: 'unavailable', message: 'temporary failure' } }
        },
        async response(frame) {
          if (!frame.result?.open?.blocks) return frame
          await retry.promise
          const activity = frame.result.open.blocks.flatMap(b => b.rows ?? []).find(row => row.key === 'read-1')
          activity.blocks.push({ kind: 'text', text: long })
          return frame
        },
      }),
    })
    t.after(() => { retry.resolve(); return context.close() })
    page.setDefaultTimeout(5000)
    await page.getByTestId('empty-session').waitFor()
    const activate = locator => phone ? locator.tap() : locator.click()
    const submit = async text => {
      await page.getByTestId('composer-input').fill(text)
      await activate(page.getByTestId('send'))
    }
    await submit('before the card\n'.repeat(40))
    await page.getByText('Fixture prompt completed').first().waitFor()
    // The reply streams before settlement. The Worker must start its own turn.
    await page.getByTestId('stop').waitFor({ state: 'hidden' })
    await submit('/mogu-worker')
    await page.getByText('worker fixture done').first().waitFor({ timeout: 15000 })
    await pinWorker(page)
    const row = task(page, 0)
    const main = page.getByTestId('transcript')
    const settle = () => page.waitForFunction(() => {
      const el = document.querySelector('[data-testid="transcript"]')
      return el.scrollHeight - el.clientHeight - el.scrollTop <= 1
    })
    await settle()
    const layout = await workerCard(page).evaluate(card => {
      const head = card.querySelector('[data-testid="tool-head"]')
      const rows = [...card.querySelectorAll('button[data-display-row="line"]')]
      const check = svg => {
        if (!svg) return null
        const { width, height } = svg.getBoundingClientRect()
        const { stroke, strokeWidth } = getComputedStyle(svg)
        return { width, height, stroke, strokeWidth, path: svg.innerHTML }
      }
      return {
        height: head.offsetHeight, check: check(head.querySelector('svg.text-success')),
        pitch: rows[1].getBoundingClientRect().top - rows[0].getBoundingClientRect().top,
        rows: rows.map(row => ({
          height: row.offsetHeight, overflow: row.scrollWidth - row.clientWidth,
          check: check(row.querySelector('[data-display-marker][aria-label="completed"] svg')),
        })),
      }
    })
    assert.ok(layout.check)
    assert.equal(layout.pitch, layout.height, JSON.stringify(layout))
    for (const line of layout.rows) {
      assert.equal(line.height, layout.height)
      assert.ok(line.overflow <= 1)
      assert.deepEqual(line.check, layout.check)
    }
    const top = el => el.scrollTop
    const before = await main.evaluate(top)
    assert.ok(before > 0)
    await activate(row)
    await view(page).getByRole('alert').filter({ hasText: 'View unavailable' }).waitFor()
    await activate(view(page).getByTestId('tool-view-retry'))
    await inspector(page).locator('[data-testid="tool-view-page"][aria-busy="true"]').waitFor()
    retry.resolve()
    await view(page).getByText('WORKER_TASK_ONE_DONE', { exact: false }).waitFor()
    assert.equal(requests.length, 2)
    assert.deepEqual(requests[1], requests[0])
    const activity = view(page).locator('[data-activity-head]')
    const body = view(page).locator('[data-activity-body]')
    assert.equal(await activity.getAttribute('aria-expanded'), 'false')
    await activate(activity)
    assert.match(await body.innerText(), /worker\.go/)
    assert.ok((await body.innerText()).includes(long))
    const scroller = inspector(page).locator('[data-page]').filter({ has: page.getByTestId('tool-view-page') })
    assert.ok(await scroller.evaluate(el => el.scrollWidth <= el.clientWidth + 1 && el.scrollHeight > el.clientHeight * 2))
    await activate(activity)
    assert.equal(await body.count(), 0)
    await activate(activity)
    const retryReads = ['session.toolView', 'session.toolView']
    assert.deepEqual(reads, retryReads)
    assert.equal(requests.length, 2, 'folds must not re-read the task')
    const taskShot = await shot(page, phone ? 'worker-mobile-report' : 'worker-desktop-report')
    await activate(inspector(page).getByTestId('inspector-close'))
    await expectFocus(row)
    await settle()
    assert.equal(await main.evaluate(top), before)
    assert.deepEqual(reads, retryReads)
    assert.deepEqual(errors, [])
    t.diagnostic(`Retry and folds: ${JSON.stringify(reads)}; restored scroll ${before}; ${taskShot}`)
  })
}

test('tool details open in the pane and close with Esc', async () => {
  const { context, page, errors } = await site.open()
  await page.getByTestId('empty-session').waitFor()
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
  const { context, page, errors } = await site.open()
  await page.getByTestId('empty-session').waitFor()
  await sendSettled(page, 'FORK_FIRST_TURN')
  await sendSettled(page, 'FORK_SECOND_TURN')
  await page.waitForFunction(() => document.querySelectorAll('[data-role="user"]').length >= 2)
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
  await page.locator(`[data-testid="active-entry"][title="${sourceFile}"]`).click()
  await main.getByText('FORK_SECOND_TURN').waitFor({ timeout: 10000 })
  assert.equal(await page.getByTestId('composer-input').inputValue(), 'source draft')
  assert.deepEqual(errors, [])
  console.log('screenshots', picker, forked)
  await context.close()
})

test('phone: the pane covers the screen', async t => {
  const { context, page, errors } = await site.open({ width: 390, height: 844 })
  await page.getByTestId('empty-session').waitFor()
  const release = await startWorker(t, page)
  const row = task(page, 0)
  await row.waitFor({ timeout: 15000 })
  await pinWorker(page)
  const card = await shot(page, 'worker-mobile-card')
  await row.click()
  release()
  await view(page).getByText('WORKER_TASK_ONE_DONE', { exact: false }).waitFor({ timeout: 15000 })
  const box = await inspector(page).boundingBox()
  assert.ok(box && box.width >= 380, 'the pane should cover the phone screen')
  const report = view(page)
  const activity = report.locator('[data-activity-head]')
  assert.equal(await activity.getAttribute('aria-expanded'), 'false')
  await activity.click()
  assert.match(await report.locator('[data-activity-body]').innerText(), /worker\.go/)
  assert.ok(await report.evaluate(el => el.scrollWidth - el.clientWidth) <= 1, 'the open report scrolls sideways')
  const pane = await shot(page, 'worker-mobile-task')
  await page.getByTestId('inspector-close').click()
  await inspector(page).waitFor({ state: 'hidden' })
  assert.deepEqual(errors, [])
  console.log('screenshots', card, pane)
  await context.close()
})
