// Details pane, Worker task conversations and "Fork from here", against the
// fake Pi. Run with the Worker bridge on:
//
//   MOGU_TEST_BRIDGE=worker bash scripts/e2e.sh e2e/worker.spec.mjs
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { browserFixture, installPlugins, send, sendSettled, shot } from './helpers.mjs'

const site = browserFixture(() => {
  if (process.env.MOGU_TEST_BRIDGE !== 'worker') throw new Error('run with MOGU_TEST_BRIDGE=worker')
  return installPlugins(['worker'])
})

const inspector = (page) => page.getByTestId('inspector')
const workerCard = (page) => page.getByTestId('transcript').locator('[data-testid="tool-card"][data-tool="worker"]').last()
const task = (page, index) => workerCard(page).locator(`button[data-tool-view-key="${index}"]`)
const view = page => inspector(page).getByTestId('tool-view-page')
const full = page => view(page).getByRole('button', { name: 'Full transcript' })

async function openRecording(page, index) {
  await task(page, index).click()
  await full(page).click({ timeout: 5000 })
  await inspector(page).getByTestId('subsession-page').waitFor({ timeout: 5000 })
}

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

test('a Worker task conversation grows live to completed, read-only', async () => {
  const views = [], reads = [], chunks = []
  const { context, page, errors } = await site.open(undefined, { onSocket(ws) {
    ws.on('framesent', ({ payload }) => {
      const { method, params } = JSON.parse(payload)
      if (method === 'session.toolView') views.push(params)
      if (method === 'session.workerTranscript') reads.push(params)
      if (method === 'session.itemChunk') chunks.push(params)
    })
  } })
  await page.getByTestId('home').waitFor()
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
  await full(page).waitFor({ timeout: 5000 })
  assert.equal(await pane.getAttribute('data-depth'), '1')
  assert.match(await view(page).innerText(), /Port worker cards objective/)
  assert.ok(views[0]?.target && views[0].item)
  assert.equal(chunks.length, 0)
  assert.equal(reads.length, 0)
  assert.equal(await pane.getByTestId('subsession-page').count(), 0)
  console.log('Task before Full transcript:', { views: views.length, itemChunk: chunks.length, workerTranscript: reads.length })
  assert.match(await page.getByTestId('inspector-title').innerText(), /Port worker cards/)
  await full(page).click()
  await pane.getByText('WORKER_CHILD_PROMPT 1').waitFor({ timeout: 10000 }).catch(async err => {
    throw new Error(`Expected the live child transcript; revisions: ${reads.map(r => r.revision)}; pane: ${(await pane.innerText()).slice(0, 100)}`, { cause: err })
  })
  // While the task runs the page is live and grows: thinking and the running
  // tool show at once, without a status line or a toggle.
  const sub = pane.getByTestId('subsession-page')
  const seen = []
  for (let i = 0; i < 100; i++) {
    seen.push(await sub.evaluate((el) => ({
      live: el.dataset.live,
      thinking: [...el.querySelectorAll('[data-testid="thinking-text"]')].some((n) => n.offsetWidth > 0 && n.textContent.includes('WORKER_CHILD_THINKING')),
      tool: el.querySelector('[data-testid="subsession-tool"][data-tool="read"]')?.dataset.status ?? '',
      progress: !!el.querySelector('[data-testid="subsession-progress"]'),
    })))
    if ((await pane.getByText('WORKER_CHILD_DONE 1').count()) > 0) break
    await page.waitForTimeout(100)
  }
  assert.ok(seen.some((s) => s.live === 'true' && s.progress), 'never live: ' + JSON.stringify(seen))
  // The fixture's read call may already be done when the page first reads.
  assert.ok(seen.some((s) => s.live === 'true' && s.thinking && (s.tool === 'running' || s.tool === 'done')),
    'live thinking and the running tool were not visible by default: ' + JSON.stringify(seen))
  // Inherited parent history is never shown.
  assert.equal(await pane.getByText('INHERITED_PARENT_MARKER').count(), 0)
  await pane.getByText('WORKER_CHILD_DONE 1').waitFor({ timeout: 15000 })
  await pane.locator('[data-testid="subsession-page"][data-ended="true"]').waitFor({ timeout: 10000 })
  assert.equal(await sub.getAttribute('data-live'), 'false')
  assert.equal(await sub.getAttribute('data-incomplete'), 'false')
  assert.equal(await pane.getAttribute('data-depth'), '2')
  assert.equal(reads[0].task, 0)
  assert.equal(reads[0].revision, 0)
  assert.ok(reads.some(r => r.id && r.revision > 0), 'no incremental read')
  console.log('Full transcript revisions:', reads.map(r => r.revision))
  assert.equal(await pane.getByTestId('subsession-progress').count(), 0)
  const header = sub.getByTestId('subsession-header')
  await header.waitFor()
  const fields = await header.locator('p').allInnerTexts()
  assert.equal(fields.length, 2)
  assert.match(fields[0], /^Model:?\s*test\/fixture-worker$/)
  assert.match(fields[1], /^Thinking:?\s*high$/)
  // The header stays above one continuous recording: no status line, no
  // introduction (the recording has its own prompt), no chat bubbles.
  assert.equal(await pane.getByTestId('subsession-status').count(), 0)
  assert.equal(await pane.getByTestId('subsession-intro').count(), 0)
  assert.doesNotMatch(await pane.innerText(), /Read-only|只读/)
  assert.equal(await pane.locator('[data-recording]').count(), 1)
  assert.equal(await pane.locator('[data-testid="tool-card"], [data-testid="message-actions"]').count(), 0, 'chat cards in the recording')
  const roles = await pane.locator('[data-recording] > [data-role]').evaluateAll((els) => els.map((el) => ({
    role: el.dataset.role, bg: getComputedStyle(el).backgroundColor, text: el.textContent })))
  assert.ok(roles.some((r) => r.role === 'user') && roles.some((r) => r.role === 'assistant'), JSON.stringify(roles))
  assert.ok(roles.findIndex((r) => r.text.includes('WORKER_CHILD_PROMPT 1')) < roles.findIndex((r) => r.text.includes('WORKER_CHILD_DONE 1')), 'the recording runs in order')
  for (const r of roles) assert.ok(r.bg === 'rgba(0, 0, 0, 0)' || r.bg === 'transparent', 'a bubble: ' + JSON.stringify(r))
  assert.match(await pane.getByTestId('thinking-text').first().innerText(), /WORKER_CHILD_THINKING/)
  const tool = pane.locator('[data-testid="subsession-tool"][data-tool="read"]')
  assert.equal(await tool.getAttribute('data-status'), 'done')
  // One collapsed line: status, name and the path. A click opens the body.
  const head = tool.locator('button[aria-expanded]')
  assert.equal(await head.getAttribute('aria-expanded'), 'false')
  assert.match(await head.innerText(), /✓\s*read[\s\S]*cards\.go/)
  assert.equal(await tool.locator('[data-log-value]').count(), 0)
  await head.click()
  assert.equal(await head.getAttribute('aria-expanded'), 'true')
  // Arguments are indented JSON; the output follows.
  assert.equal(await tool.locator('[data-log-value="arguments"] pre').innerText(), '{\n  "path": "cards.go"\n}')
  assert.match(await tool.locator('[data-log-value="output"] pre').innerText(), /WORKER_CHILD_TOOL_OUTPUT/)
  assert.equal(await pane.locator('[data-testid="composer-input"]').count(), 0, 'the recording must be read-only')
  await page.getByText('worker fixture done').first().waitFor({ timeout: 10000 })
  // No lingering detail loader above the recording.
  await pane.getByTestId('tool-load').waitFor({ state: 'detached', timeout: 5000 }).catch(async (err) => {
    throw new Error('the details load stays above the finished recording: ' + await pane.getByTestId('tool-load').innerText(), { cause: err })
  })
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
  // Esc goes back one level at a time. The task updated behind the recording.
  await page.keyboard.press('Escape')
  await expectFocus(full(page))
  await view(page).getByText('WORKER_TASK_ONE_DONE').waitFor({ timeout: 5000 })
  assert.ok(views.length > 1, 'the task did not refresh from its live state')
  assert.equal(chunks.length, 0)
  assert.equal(await pane.getAttribute('data-depth'), '1')
  assert.equal(await pane.getByTestId('subsession-page').count(), 0)
  await page.keyboard.press('Escape')
  await pane.waitFor({ state: 'hidden' })
  await expectFocus(row)
  assert.equal(await page.getByTestId('composer-input').inputValue(), 'draft stays')

  // The second task's recording is complete from the start.
  await openRecording(page, 1)
  await inspector(page).getByText('WORKER_CHILD_DONE 2').waitFor({ timeout: 10000 })
  await page.getByTestId('inspector-close').click()
  assert.deepEqual(errors, [])
  console.log('screenshot', desktop)
  await context.close()
})

test('unreadable recordings show the task introduction or keep what was read', async () => {
  const { context, page, errors } = await site.open(undefined, {
    routeRPC: () => ({ request({ method, params, id }) {
      // The descriptor can disappear between a successful task read and open.
      if (method === 'session.workerTranscript' && params.task === 4)
        return { id, error: { code: 'unavailable', reason: 'not_recorded', message: 'not saved' } }
    } }),
  })
  await page.getByTestId('home').waitFor()
  await send(page, '/mogu-worker-broken')
  await page.getByText('worker fixture done').first().waitFor({ timeout: 15000 })
  await pinWorker(page)
  await task(page, 4).waitFor({ timeout: 15000 })
  const reason = inspector(page).getByTestId('subsession-reason')
  const intro = inspector(page).getByTestId('subsession-intro')

  // Missing: the reason and the task's own introduction.
  await openRecording(page, 0)
  await reason.waitFor({ timeout: 10000 })
  assert.match(await reason.innerText(), /(missing or was cleaned up|不存在或已清理)/)
  assert.match(await intro.innerText(), /Missing recording objective/)
  const missing = await shot(page, 'worker-desktop-missing')

  // Incomplete: the conversation is kept, marked, with the original error.
  await openRecording(page, 1)
  const note = inspector(page).getByTestId('subsession-incomplete')
  await note.waitFor({ timeout: 10000 })
  assert.match(await note.innerText(), /WORKER_CHILD_CRASHED/)
  await inspector(page).getByText('WORKER_CHILD_READING').waitFor()
  const sub = inspector(page).getByTestId('subsession-page')
  assert.equal(await sub.getAttribute('data-incomplete'), 'true')
  assert.equal(await sub.getAttribute('data-live'), 'false')
  assert.equal(await inspector(page).getByTestId('subsession-status').count(), 0)
  assert.match(await note.innerText(), /(Incomplete recording|记录不完整)/)
  // A recording stopped mid-call marks the call, not a running spinner.
  const interrupted = sub.locator('[data-testid="subsession-tool"][data-tool="read"]')
  assert.notEqual(await interrupted.getAttribute('data-status'), 'running')
  const head = interrupted.locator('button[aria-expanded]')
  assert.equal(await head.getAttribute('aria-expanded'), 'false')
  await head.click()
  assert.equal(await head.getAttribute('aria-expanded'), 'true')
  assert.match(await interrupted.locator('[data-log-value="arguments"] pre').innerText(), /cards\.go/)
  assert.equal(await interrupted.locator('[data-log-value="output"]').count(), 0)
  await head.click()
  assert.equal(await head.getAttribute('aria-expanded'), 'false')
  // The original prompt replaces the introduction even on partial reads.
  await sub.getByText('WORKER_CHILD_PROMPT 4').waitFor({ timeout: 5000 })
  assert.equal(await intro.count(), 0)
  const incomplete = await shot(page, 'worker-desktop-incomplete')
  await page.getByTestId('inspector-back').click()
  assert.match(await view(page).innerText(), /Incomplete recording objective/)

  // Distinguish an absent recording from a malformed one.
  await task(page, 2).click()
  // With no saved descriptor the daemon offers the task, not a dead link.
  await view(page).getByText('No recording objective', { exact: false }).waitFor({ timeout: 5000 })
  assert.equal(await full(page).count(), 0)
  await openRecording(page, 3)
  await reason.filter({ hasText: /invalid|无效/ }).waitFor({ timeout: 10000 })
  assert.match(await intro.innerText(), /Invalid recording objective/)
  await openRecording(page, 4)
  await reason.filter({ hasText: /No recording was saved|未保存会话记录/ }).waitFor({ timeout: 5000 })
  assert.match(await intro.innerText(), /Slow recording objective/)
  // The session itself is still there.
  await page.getByText('worker fixture done').first().waitFor()
  assert.deepEqual(errors, [])
  console.log('screenshots', missing, incomplete)
  await context.close()
})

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
          if (method === 'session.workerTranscript') reads.push([method, params.task, params.revision])
          if (method === 'session.itemChunk') reads.push(method)
          if (method !== 'session.toolView') return
          reads.push(method)
          requests.push(params)
          if (requests.length === 1) return { id, error: { code: 'unavailable', message: 'temporary failure' } }
        },
        async response(frame) {
          const snap = frame.result
          if (!phone && snap?.meta && Array.isArray(snap.items)) {
            patch = { session: snap.meta.session, revision: snap.revision + 1, items: { start: snap.itemBase ?? 0, items: snap.items } }
          }
          if (!frame.result?.open?.blocks) return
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
    await page.getByTestId('home').waitFor()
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
  const { context, page, errors } = await site.open()
  await page.getByTestId('home').waitFor()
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
    routeRPC: () => ({ request({ method, id, params }) {
      if (method !== 'session.workerTranscript') return
      const result = { id: 'long-task', revision: 1, busy: true, ended: false }
      return { id, result: params.revision ? { ...result, unchanged: true } : { ...result, items } }
    } }),
  })
  t.after(() => context.close())
  await page.getByTestId('home').waitFor()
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
  await page.getByTestId('home').waitFor()
  await send(page, '/mogu-worker')
  const row = task(page, 0)
  await row.waitFor({ timeout: 15000 })
  await pinWorker(page)
  const card = await shot(page, 'worker-mobile-card')
  await openRecording(page, 0)
  await inspector(page).getByText('WORKER_CHILD_DONE 1').waitFor({ timeout: 15000 })
  const box = await inspector(page).boundingBox()
  assert.ok(box && box.width >= 380, 'the pane should cover the phone screen')
  // The same single recording fits the narrow screen: thinking and tools
  // visible, nothing scrolls sideways.
  const sub = inspector(page).getByTestId('subsession-page')
  await inspector(page).locator('[data-testid="subsession-page"][data-ended="true"]').waitFor({ timeout: 10000 })
  assert.ok(await inspector(page).getByTestId('thinking-text').first().isVisible())
  assert.ok(await inspector(page).getByTestId('subsession-tool').first().isVisible())
  assert.equal(await inspector(page).getByTestId('subsession-status').count(), 0)
  const over = await sub.evaluate((el) => el.scrollWidth - el.clientWidth)
  assert.ok(over <= 1, 'the recording scrolls sideways: ' + over)
  // Each tool is one line on the narrow screen until opened.
  const head = inspector(page).locator('[data-testid="subsession-tool"][data-tool="read"] button[aria-expanded]')
  const lines = () => head.evaluate((el) => el.getBoundingClientRect().height / parseFloat(getComputedStyle(el).lineHeight))
  assert.equal(await head.getAttribute('aria-expanded'), 'false')
  assert.ok(await lines() < 2, 'the tool row wraps: ' + await lines())
  await head.click()
  assert.match(await inspector(page).locator('[data-testid="subsession-tool"][data-tool="read"] [data-log-value="output"]').innerText(), /WORKER_CHILD_TOOL_OUTPUT/)
  assert.ok(await sub.evaluate((el) => el.scrollWidth - el.clientWidth) <= 1, 'the opened tool scrolls sideways')
  await inspector(page).getByTestId('tool-load').waitFor({ state: 'detached', timeout: 5000 })
  const pane = await shot(page, 'worker-mobile-task')
  await page.getByTestId('inspector-close').click()
  await inspector(page).waitFor({ state: 'hidden' })
  assert.deepEqual(errors, [])
  console.log('screenshots', card, pane)
  await context.close()
})

test('dark theme', async () => {
  const { context, page, errors } = await site.open({ width: 1440, height: 900 }, { colorScheme: 'dark' })
  await page.getByTestId('home').waitFor()
  await send(page, '/mogu-worker-broken')
  await page.getByText('worker fixture done').first().waitFor({ timeout: 15000 })
  await pinWorker(page)
  await task(page, 1).waitFor({ timeout: 15000 })
  await openRecording(page, 1)
  await inspector(page).getByTestId('subsession-incomplete').waitFor({ timeout: 10000 })
  const dark = await shot(page, 'worker-desktop-dark')
  assert.deepEqual(errors, [])
  console.log('screenshot', dark)
  await context.close()
})
