// Native Pi task reports, inspector navigation and "Fork from here".
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { browserFixture, installPlugins, send, sendSettled, shot } from './helpers.mjs'

const site = browserFixture(() => installPlugins(['worker']))

const inspector = (page) => page.getByTestId('inspector')
const workerCard = (page) => page.getByTestId('transcript').locator('[data-testid="tool-card"][data-tool="worker"]').last()
const task = (page, index) => workerCard(page).locator(`button[data-tool-view-key="${index}"]`)
const view = page => inspector(page).getByTestId('tool-view-page')
const full = page => view(page).getByRole('button', { name: 'Full transcript' })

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

test('native Pi refreshes a live task report without offering recordings', async () => {
  const views = [], reads = [], chunks = []
  const { context, page, errors } = await site.open(undefined, { onSocket(ws) {
    ws.on('framesent', ({ payload }) => {
      const { method, params } = JSON.parse(payload)
      if (method === 'session.toolView') views.push(params)
      if (method === 'session.workerTranscript') reads.push(params)
      if (method === 'session.itemChunk') chunks.push(params)
    })
  } })
  await page.getByTestId('empty-session').waitFor()
  await send(page, '/mogu-worker')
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
  assert.equal(await full(page).count(), 0)
  assert.equal(await pane.getAttribute('data-depth'), '1')
  assert.match(await view(page).innerText(), /Port worker cards objective/)
  assert.ok(views[0]?.target && views[0].item)
  assert.equal(chunks.length, 0)
  assert.equal(reads.length, 0)
  assert.equal(await pane.getByTestId('subsession-page').count(), 0)
  assert.match(await page.getByTestId('inspector-title').innerText(), /Port worker cards/)
  // Native tool updates refresh the report while it is open.
  await view(page).getByText('WORKER_TASK_ONE_DONE').waitFor({ timeout: 5000 })
  assert.ok(views.length > 1, 'the task did not refresh from its live state')
  assert.equal(chunks.length, 0)
  assert.equal(await full(page).count(), 0)
  const desktop = await shot(page, 'worker-desktop-task')
  await page.keyboard.press('Escape')
  await pane.waitFor({ state: 'hidden' })
  await expectFocus(row)
  assert.equal(await page.getByTestId('composer-input').inputValue(), 'draft stays')

  await task(page, 1).click()
  await view(page).getByText('WORKER_TASK_TWO_DONE', { exact: false }).waitFor({ timeout: 5000 })
  assert.equal(await full(page).count(), 0)
  assert.deepEqual(reads, [], 'native Pi must not issue recording reads')
  await page.getByTestId('inspector-close').click()
  assert.deepEqual(errors, [])
  console.log('screenshot', desktop)
  await context.close()
})

// Only the simulated recording-capable backend below supplies these optional
// public fields. The real Pi capability and reports are checked above.
function offerRecording(frame) {
  const meta = frame.event === 'session.patch' ? frame.data?.meta : frame.result?.meta
  if (meta?.actions) meta.actions.workerTranscript = true
  if (frame.result?.open?.blocks) {
    frame.result.transcript = { kind: 'subsession', task: 0, collapseTools: true }
  }
  return frame
}

// Fail the first read, hold the retry and lengthen the activity for scrolling.
// Desktop also replaces the recording offered by the same task on refresh.
for (const phone of [false, true]) {
  test(`${phone ? 'phone' : 'desktop'}: slow task retry, local details and two-level return`, async t => {
    const requests = [], reads = []
    let patch
    const long = 'very_long_path_'.repeat(400) + '/last-file.go'
    const retry = Promise.withResolvers()
    const { context, page, errors } = await site.open({ width: phone ? 390 : 1440, height: 640 }, {
      isMobile: phone, hasTouch: phone,
      routeRPC: () => ({
        request({ method, params, id }) {
          if (method === 'session.workerTranscript') {
            reads.push([method, params.task, params.revision])
            return { id, result: { id: 'recorded-task', revision: 1, ended: true, items: [
              { id: 'read', role: 'tool', toolName: 'read', hasResult: true, text: 'WORKER_CHILD_TOOL_OUTPUT' },
              { id: 'done', role: 'assistant', text: 'WORKER_CHILD_DONE 1' },
            ] } }
          }
          if (method === 'session.itemChunk') reads.push(method)
          if (method !== 'session.toolView') return
          reads.push(method)
          requests.push(params)
          if (requests.length === 1) return { id, error: { code: 'unavailable', message: 'temporary failure' } }
        },
        async response(frame) {
          offerRecording(frame)
          const snap = frame.result
          if (!phone && snap?.meta && Array.isArray(snap.items)) {
            patch = { session: snap.meta.session, revision: snap.revision + 1, items: { start: snap.itemBase ?? 0, items: snap.items } }
          }
          if (!frame.result?.open?.blocks) return frame
          await retry.promise
          if (!phone && requests.length === 3) {
            frame.result.transcript.task = 1
            frame.result.open.blocks.push({ kind: 'text', text: 'Recording changed' })
          }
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
    await submit('/mogu-worker')
    await page.getByText('worker fixture done').first().waitFor({ timeout: 15000 })
    if (!phone) {
      // Take a settled snapshot to replay as a parent update, without racing the live batch.
      await page.addInitScript(() => { window.__onRPCSocket = push => { window.pushRPC = push } })
      await page.reload()
      await page.getByText('worker fixture done').first().waitFor()
    }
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
    assert.equal(await full(page).count(), 0)
    await activate(view(page).getByTestId('tool-view-retry'))
    await inspector(page).locator('[data-testid="tool-view-page"][aria-busy="true"]').waitFor()
    assert.equal(await full(page).count(), 0)
    retry.resolve()
    await full(page).waitFor()
    assert.equal(requests.length, 2)
    assert.deepEqual(requests[1], requests[0])
    assert.match(await view(page).innerText(), /WORKER_TASK_ONE_DONE/)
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
    // Leave the button in view for touch; on desktop use the focused button
    // from the end of the long activity, so refocusing must not scroll to top.
    await full(page).focus()
    const saved = await scroller.evaluate((el, phone) => {
      el.scrollTop = phone ? 12 : el.scrollHeight
      return el.scrollTop
    }, phone)
    assert.ok(saved > 0)
    const retryReads = ['session.toolView', 'session.toolView']
    assert.deepEqual(reads, retryReads)
    assert.equal(requests.length, 2, 'folds must not re-read the task')
    const taskShot = await shot(page, phone ? 'worker-mobile-report' : 'worker-desktop-report')
    if (phone) await full(page).tap()
    else await page.keyboard.press('Enter')
    await inspector(page).getByText('WORKER_CHILD_DONE 1').waitFor()
    const recording = ['session.workerTranscript', 0, 0]
    assert.deepEqual(reads, [...retryReads, recording])
    await activate(inspector(page).getByTestId('inspector-back'))
    await expectFocus(full(page))
    assert.equal(await scroller.evaluate(top), saved)
    assert.equal(await activity.getAttribute('aria-expanded'), 'true')
    if (!phone) {
      // Reopen from the restored focus. A changed recording must unwind the
      // expanded read, not follow the new task or scroll the parent to its button.
      await page.keyboard.press('Enter')
      const pane = inspector(page)
      const child = pane.getByTestId('subsession-tool')
      await child.locator('button[aria-expanded]').click()
      await child.getByText(/WORKER_CHILD_TOOL_OUTPUT/).waitFor()
      assert.equal(await pane.getAttribute('data-depth'), '2')
      assert.ok(patch)
      await page.evaluate(data => window.pushRPC({ event: 'session.patch', data }), patch)
      await view(page).getByText('Recording changed').waitFor({ state: 'attached' })
      assert.deepEqual(requests[2], requests[0])
      assert.equal(await pane.getAttribute('data-depth'), '1')
      assert.equal(await pane.getByTestId('subsession-page').count(), 0)
      await expectFocus(full(page))
      assert.equal(await scroller.evaluate(top), saved)
    }
    await activate(inspector(page).getByTestId('inspector-close'))
    await expectFocus(row)
    await settle()
    assert.equal(await main.evaluate(top), before)
    assert.deepEqual(reads, phone ? [...retryReads, recording] : [...retryReads, recording, recording, 'session.toolView'])
    assert.deepEqual(errors, [])
    t.diagnostic(`Retry and folds: ${JSON.stringify(reads)}; restored scroll ${saved}/${before}; ${taskShot}`)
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

test('phone: a long live Worker task stops at the progress row', async (t) => {
  const items = Array.from({ length: 60 }, (_, i) => ({
    id: `read-${i}`, role: 'tool', toolName: 'read', arguments: { path: `file-${i}` },
    hasResult: i < 59, running: i === 59,
  }))
  const { context, page, errors } = await site.open({ width: 390, height: 844 }, {
    isMobile: true, hasTouch: true,
    routeRPC: () => ({
      response: offerRecording,
      request({ method, id, params }) {
        if (method !== 'session.workerTranscript') return
        const result = { id: 'long-task', revision: 1, busy: true, ended: false }
        return { id, result: params.revision ? { ...result, unchanged: true } : { ...result, items } }
      },
    }),
  })
  t.after(() => context.close())
  await page.getByTestId('empty-session').waitFor()
  await page.getByTestId('composer-input').fill('/mogu-worker')
  await page.getByTestId('send').tap()
  await task(page, 0).tap({ timeout: 15000 })
  await full(page).tap({ timeout: 5000 })
  const progress = inspector(page).getByTestId('subsession-progress').filter({ hasText: 'Running…' })
  await progress.waitFor()
  const scroll = await progress.evaluate(row => {
    const log = row.closest('[data-testid="subsession-page"]')
    const pane = log.closest('[data-page]')
    log.scrollTop = 0
    const start = log.scrollTop
    log.scrollTop = log.scrollHeight
    // Try to scroll the outer pane as far as Chromium allows after the log ends.
    pane.scrollTop = pane.scrollHeight
    return {
      travel: log.scrollTop - start, height: log.clientHeight, extra: pane.scrollTop,
      gap: pane.getBoundingClientRect().bottom - row.getBoundingClientRect().bottom,
    }
  })
  t.diagnostic(`Worker scroll (px): ${JSON.stringify(scroll)}`)
  assert.ok(scroll.travel > scroll.height, 'the recording must scroll by more than a screen')
  assert.ok(scroll.extra <= 1, 'the inspector must not scroll past the recording')
  assert.ok(scroll.gap >= 0 && scroll.gap <= 24, 'Running… must stay just above the bottom edge')
  assert.deepEqual(errors, [])
})

test('phone: the pane covers the screen', async () => {
  const { context, page, errors } = await site.open({ width: 390, height: 844 })
  await page.getByTestId('empty-session').waitFor()
  await send(page, '/mogu-worker')
  const row = task(page, 0)
  await row.waitFor({ timeout: 15000 })
  await pinWorker(page)
  const card = await shot(page, 'worker-mobile-card')
  await row.click()
  await view(page).getByText('WORKER_TASK_ONE_DONE', { exact: false }).waitFor({ timeout: 15000 })
  assert.equal(await full(page).count(), 0)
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

test('dark theme', async () => {
  const { context, page, errors } = await site.open({ width: 1440, height: 900 }, { colorScheme: 'dark' })
  await page.getByTestId('empty-session').waitFor()
  await send(page, '/mogu-worker')
  await page.getByText('worker fixture done').first().waitFor({ timeout: 15000 })
  await pinWorker(page)
  await task(page, 1).click()
  await view(page).getByText('WORKER_TASK_TWO_DONE', { exact: false }).waitFor({ timeout: 5000 })
  assert.equal(await full(page).count(), 0)
  const dark = await shot(page, 'worker-desktop-dark')
  assert.deepEqual(errors, [])
  console.log('screenshot', dark)
  await context.close()
})
