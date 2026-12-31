// Browser test of the transcript: messages, thinking, tool groups and cards,
// summaries, images, the details page, following the end, and performance
// with 300+ messages. Run with: bash scripts/e2e.sh e2e/transcript.spec.mjs
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { appendFile, readFile } from 'node:fs/promises'
import { join } from 'node:path'
import { afterLayout, assertColumnsAligned, browserFixture, contentColumns, send, sendSettled, shot, pairPage, poll, RoutedWire, newLiveSession, waitForPalette } from './helpers.mjs'
import { routeRPC } from './rpc.mjs'

const site = browserFixture()

// A 12×12 PNG (a purple gradient), base64.
const PNG =
  'iVBORw0KGgoAAAANSUhEUgAAAAwAAAAMCAYAAABWdVznAAAA90lEQVR42hXLIUJEIRQAwL3lP8hmMluxYsWKFStWrM+K2WxdhzBxbvfr73m/fvnhmy8++eCdN1554fG8JSEJSUhCEpKQhCQkIQlJSCdkIQtZyEIWspCFLGQhC1nIJxShCEUoQhGKUIQiFKEIRSgnVKEKVahCFapQhSpUoQpVqCc0oQlNaEITmtCEJjShCU1oJ3ShC13oQhe60IUudKELXegnDGEIQxjCEIYwhCEMYQhDGCdMYQpTmMIUpjCFKUxhClOYJyxhCUtYwhKWsIQlLGEJS1gnhBBCCCGEEEIIIYQQQghxwha2sIUtbGELW9jCFrawhX09nv8RcouARhB2DwAAAABJRU5ErkJggg=='

const calls = /^\s*2\s*(calls|次调用)/

// The fixture streams the full reply before the run ends. Check the actual
// tail, not a previous identical reply or the submitting client's ACK.
// Reloading a busy snapshot can let real patches overtake the fixture revisions.
async function waitForTurn(page, prompt) {
  await page.waitForFunction(text => {
    const rows = document.querySelectorAll('[data-testid="transcript"] :is([data-role="user"], [data-role="reply"])')
    const user = rows[rows.length - 2]
    const reply = rows[rows.length - 1]
    return user?.dataset.role === 'user' && user.innerText.split('\n')[0] === text &&
      reply.dataset.role === 'reply' && reply.checkVisibility() && reply.innerText.trim() === 'Fixture prompt completed' &&
      !document.querySelector('[data-testid="stop"], [data-testid="working"][data-state="spin"]')
  }, prompt, { timeout: 15000 })
  await afterLayout(page)
}

test('transcript rendering, details, following and performance', async (t) => {
  const wire = new RoutedWire()
  t.after(() => wire.close())
  await wire.connect()
  let chunks = 0
  const { context, page, errors } = await site.open(undefined, { onSocket(ws) {
    ws.on('framesent', e => { if (JSON.parse(e.payload).method === 'session.itemChunk') chunks++ })
  } })
  t.after(() => context.close())
  const metrics = {}

  // ---- a session with the fake Pi's initial history ----
  const handle = await newLiveSession(page, wire)
  await wire.bind(handle)

  const transcript = page.getByTestId('transcript')
  // The scroll area takes focus for scrolling keys but draws no focus ring.
  await page.keyboard.press('Shift')
  assert.equal(await transcript.evaluate((el) => { el.focus(); const s = getComputedStyle(el).outlineStyle; el.blur(); return s }), 'none')
  // Thinking is folded; it opens on click.
  await transcript.getByTestId('thinking-toggle').first().click()
  await transcript.getByText('THINKING_VISIBLE_MARKER').waitFor()
  // The read and bash calls of one message form a folded group.
  const group = transcript.locator('[data-testid="tool-group"][data-count="2"]').first()
  assert.match(await group.getByTestId('tool-group-toggle').innerText(), calls)
  assert.equal(await group.getByTestId('tool-card').count(), 0)
  // The drawn radius: CSS clips a radius larger than half the height.
  const radius = el => Math.min(parseFloat(getComputedStyle(el).borderRadius), el.offsetHeight / 2)
  const corners = await group.evaluate(radius)
  assert.equal(corners, (await group.boundingBox()).height / 2, 'folded tool group has round ends')
  await group.getByTestId('tool-group-toggle').click()
  assert.deepEqual(await group.getByTestId('tool-card').evaluateAll((els) => els.map((e) => e.dataset.tool + ':' + e.dataset.status)), ['read:done', 'bash:done'])
  // The read card unfolds to the text it read.
  await group.locator('[data-tool="read"]').getByTestId('tool-toggle').click()
  await group.locator('[data-tool="read"] [data-testid="code-view"]', { hasText: 'TOOL_DEEP_LINE' }).waitFor()
  // Rows share one frame; the status leads each row. The entire line
  // toggles details, except for the separate inspector button.
  const bash = group.locator('[data-tool="bash"]')
  const head = bash.getByTestId('tool-head')
  const headerBg = await group.getByTestId('tool-group-toggle').evaluate((el) => getComputedStyle(el).backgroundColor)
  assert.notEqual(headerBg, 'rgba(0, 0, 0, 0)', 'the group header has a faint wash')
  assert.equal(await group.evaluate((el) => getComputedStyle(el).borderTopWidth), '1px')
  assert.equal(await bash.evaluate((el) => getComputedStyle(el).borderTopWidth), '0px')
  assert.equal(await group.evaluate(radius), corners, 'the expanded group keeps its radius')
  assert.equal(await bash.evaluate(radius), 0, 'rows share the outer frame')
  const headBox = await head.boundingBox()
  const statusBox = await bash.getByTestId('tool-status').boundingBox()
  assert.ok(statusBox.x - headBox.x < 20, 'status at the left of the row')
  assert.equal(await bash.getAttribute('data-open'), 'false')
  await head.click()
  await poll(async () => (await bash.getAttribute('data-open')) === 'true', 3000, 'timed out: a click on the header line unfolds')
  assert.equal(await bash.getByTestId('tool-toggle').getAttribute('aria-expanded'), 'true')
  // Following the latest reply can move the row when the tool output opens.
  await afterLayout(page)
  const openStatusBox = await bash.getByTestId('tool-status').boundingBox()
  await page.mouse.click(openStatusBox.x + openStatusBox.width / 2, openStatusBox.y + openStatusBox.height / 2)
  await poll(async () => (await bash.getAttribute('data-open')) === 'false', 3000, 'timed out: a second click folds it')
  await bash.getByTestId('tool-view').click()
  await page.getByTestId('inspector').waitFor()
  assert.equal(await bash.getAttribute('data-open'), 'false', 'View does not fold or unfold')
  await page.getByTestId('inspector-close').click()
  await group.scrollIntoViewIfNeeded()
  metrics.tools = await shot(page, 'transcript-tools')
  await group.getByTestId('tool-group-toggle').click()
  await group.getByTestId('tool-group-body').waitFor({ state: 'detached' })
  assert.equal(await group.evaluate(radius), corners, 'folding again keeps the radius')
  // Message actions (Copy, Fork…) only show on hover, keep their place and
  // are never part of a text selection.
  const turn = transcript.locator('[data-role="assistant"]', { has: page.getByTestId('message-actions') }).first()
  const actions = turn.getByTestId('message-actions')
  // hover() can scroll a partially visible reply into view. Finish that
  // scroll before measuring absolute coordinates, not during the assertion.
  const hoverReply = turn.locator('[data-role="reply"]').first()
  await hoverReply.scrollIntoViewIfNeeded()
  await afterLayout(page)
  await page.mouse.move(2, 2)
  await poll(async () => (await actions.evaluate(el => getComputedStyle(el).opacity)) === '0', 2000, 'timed out: actions hidden')
  const restBox = await actions.boundingBox()
  const rest = await actions.evaluate((el) => ({ opacity: getComputedStyle(el).opacity, select: getComputedStyle(el).userSelect, events: getComputedStyle(el).pointerEvents }))
  assert.deepEqual(rest, { opacity: '0', select: 'none', events: 'none' }, 'actions are hidden until hovered')
  await hoverReply.hover()
  await poll(async () => (await actions.evaluate((el) => getComputedStyle(el).opacity)) === '1', 2000, 'timed out: hover shows the actions')
  const hoverBox = await actions.boundingBox()
  assert.deepEqual([hoverBox.x, hoverBox.y], [restBox.x, restBox.y], 'showing the actions moves nothing')
  metrics.hoverActions = await shot(page, 'transcript-hover-actions')
  // The compaction summary is one line until opened.
  const summary = transcript.getByTestId('summary-toggle').first()
  assert.match(await summary.innerText(), /COMPACTION_BOUNDARY/)
  const turnGaps = marker => marker.evaluate(button => {
    const row = button.closest('[data-role="system"], [data-role="user"]').parentElement
    const above = [...row.previousElementSibling.querySelectorAll('[data-history-part]')].at(-1)
    const below = row.nextElementSibling.querySelector('[data-history-part]')
    const rect = button.getBoundingClientRect()
    return [rect.top - above.getBoundingClientRect().bottom, below.getBoundingClientRect().top - rect.bottom]
  })
  assert.deepEqual(await turnGaps(summary), [24, 24], 'the action row fits inside the gap above compaction')
  await group.getByTestId('tool-group-toggle').click()
  assert.deepEqual(await turnGaps(summary), [24, 24], 'folding the tool group preserves both gaps')
  await summary.evaluate(el => el.scrollIntoView({ block: 'center' }))
  metrics.summary = await shot(page, 'transcript-compaction-spacing')
  const hi = transcript.locator('[data-role="user"]', { hasText: /^hi/ }).last()
  assert.deepEqual(await turnGaps(hi), [24, 24], 'user bubble between two replies')
  assert.equal(await transcript.getByText('HIDDEN_COMPACTION_BODY').count(), 0)
  // A folded block still copies its full source.
  const pre = transcript.locator('[data-testid="markdown"] pre', { hasText: 'SCROLL_LINE_0' }).first()
  const expected = Array.from({ length: 40 }, (_, i) => 'SCROLL_LINE_' + i).join('\n') + '\n'
  const code = pre.locator('code')
  const fold = pre.locator('[data-code-fold]')
  const checkPreview = async () => {
    assert.equal(await code.textContent(), expected)
    assert.equal(await code.evaluate(el => el.scrollTop), 0)
    assert.equal(await code.evaluate(el => Math.round(el.clientHeight / parseFloat(getComputedStyle(el).lineHeight))), 18)
    assert.equal(await fold.innerText(), 'Show 22 more lines')
  }
  await checkPreview()
  await assertCodeCopy(page, pre, expected)
  await fold.click()
  assert.equal(await fold.innerText(), 'Collapse')
  assert.equal((await code.innerText()).trimEnd(), expected.trimEnd())
  assert.equal(await code.evaluate(el => Math.round(el.getBoundingClientRect().height / parseFloat(getComputedStyle(el).lineHeight))), 40)
  await fold.click()
  await checkPreview()

  // ---- a 300-line bash output ----
  const beforeBig = chunks
  await send(page, '/mogu-big')
  const big = transcript.locator('[data-testid="tool-card"][data-tool="bash"]', { hasText: 'fixture-big-output' }).last()
  await big.locator('[data-testid="tool-status"]').waitFor({ timeout: 15000 })
  await page.getByText('bash fixture done').waitFor({ timeout: 15000 })
  // Every tool card starts folded to its one-line header.
  assert.equal(await big.getAttribute('data-status'), 'done')
  assert.equal(await big.getAttribute('data-open'), 'false')
  assert.equal(await big.getByTestId('tool-body').count(), 0)
  assert.match(await big.innerText(), /BIG_LINE_1\b/)
  assert.doesNotMatch(await big.innerText(), /BIG_LINE_300/)
  await page.waitForTimeout(300)
  metrics.lightDesktop = await shot(page, 'transcript-desktop-light')
  assert.equal(chunks, beforeBig, 'a visible folded tool must not request its output')
  // The details page shows the whole output.
  let t0 = Date.now()
  await big.getByTestId('tool-view').click()
  const detail = page.getByTestId('tool-detail-output')
  await detail.waitFor()
  const detailText = await detail.innerText()
  metrics.detailOpenMs = Date.now() - t0
  assert.ok(chunks > beforeBig, 'the detail page reads the full item')
  const afterBig = chunks
  assert.match(await big.innerText(), /300 lines/)
  assert.ok(detailText.startsWith('BIG_LINE_1\n') && detailText.trimEnd().endsWith('BIG_LINE_300'), 'details lost lines')
  metrics.detail = await shot(page, 'transcript-detail')
  await page.keyboard.press('Escape')
  await detail.waitFor({ state: 'hidden' })
  // Unfolding the card shows only a short preview: the last lines.
  t0 = Date.now()
  await big.getByTestId('tool-toggle').click()
  await big.getByTestId('tool-body').getByText('BIG_LINE_300').waitFor()
  metrics.bigUnfoldMs = Date.now() - t0
  assert.equal(chunks, afterBig, 'the card reuses the detail page read')
  const preview = await big.getByTestId('tool-body').innerText()
  assert.ok(!preview.includes('BIG_LINE_1\n') && /294 more lines/.test(preview), 'the preview is not short: ' + preview.slice(0, 200))
  await big.getByTestId('tool-toggle').click()

  // ---- a call left without a result ----
  await send(page, '/mogu-incomplete')
  await transcript.locator('[data-testid="tool-card"][data-status="interrupted"]').last().waitFor({ timeout: 15000 })

  const prompt = transcript.locator('[data-role="user"]', { hasText: '/mogu-incomplete' }).last()
  assert.deepEqual(await turnGaps(prompt), [24, 24], 'user bubble before a tool')
  const desktop = page.viewportSize()
  await page.setViewportSize({ width: 390, height: 844 })
  assert.deepEqual(await turnGaps(prompt), [24, 24], 'phone user bubble before a tool')
  await page.setViewportSize(desktop)

  // ---- untrusted text stays text ----
  await sendSettled(page, '<img src=x onerror="window.__xss=1"> **not bold** [x](javascript:window.__xss=2)')
  const untrusted = transcript.locator('[data-role="user"]', { hasText: '<img src=x' })
  await untrusted.waitFor()
  await poll(() => untrusted.evaluate(el => !!el.parentElement.nextElementSibling?.querySelector('[data-history-part]')), 10000, 'reply after untrusted text')
  assert.deepEqual(await turnGaps(untrusted), [24, 24], 'user bubble after a tool')
  metrics.userSpacing = await shot(page, 'transcript-user-spacing')
  assert.equal(await page.evaluate(() => window.__xss), undefined)
  assert.equal(await transcript.locator('img[src="x"]').count(), 0)
  assert.equal(await transcript.locator('a[href^="javascript"]').count(), 0)

  // A failure to send/render an image still fails this suite, but must not
  // prevent measuring the independent bulk-history and scrolling invariants.
  await t.test('routed images are shown from data and can be opened large', async () => {
    await wire.submit('IMAGE_MSG', [{ data: PNG, mimeType: 'image/png' }])
    const thumb = transcript.locator('[data-role="user"]', { hasText: 'IMAGE_MSG' }).getByTestId('image-thumb')
    await thumb.waitFor({ timeout: 15000 })
    assert.match((await thumb.locator('img').getAttribute('src')) ?? '', /^data:image\/png;base64,/)
    await thumb.click()
    await page.getByTestId('image-viewer').waitFor()
    metrics.image = await shot(page, 'transcript-image')
    await page.keyboard.press('Escape')
    await page.getByTestId('image-viewer').waitFor({ state: 'hidden' })
  })

  // ---- bulk multi-page history (stress mode runs 150 turns & 120 scroll frames) ----
  const stress = process.env.MOGU_STRESS === '1'
  const bulkCount = stress ? 150 : 80
  const lastBulk = 'BULK_' + bulkCount
  const bulkPad = stress ? '' : ' history'.repeat(35)
  t0 = Date.now()
  for (let i = 1; i <= bulkCount; i++) {
    const body = i === 1 || i === bulkCount ? 'BULK_' + i : 'BULK_' + i + bulkPad
    await wire.submit(body)
    // The sender's receipt is not evidence that the browser kept up.
    // Check the rendered tail during the burst as well as at its end.
    if (i % 20 === 0 && i < bulkCount) await waitForTurn(page, body)
  }
  metrics.bulkSendMs = Date.now() - t0
  // While following, the newest message is in view.
  await transcript.getByText(lastBulk, { exact: true }).waitFor({ timeout: 20000 })
  await waitForTurn(page, lastBulk)
  const atEnd = await transcript.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight)
  assert.ok(atEnd < 40, 'did not follow the end: ' + atEnd)
  metrics.items = await page.evaluate(() => document.querySelectorAll('[data-role]').length)

  // Opening the long session from scratch.
  t0 = Date.now()
  await page.reload()
  await page.getByTestId('transcript').getByText(lastBulk, { exact: true }).waitFor({ timeout: 20000 })
  metrics.reloadToLastMessageMs = Date.now() - t0
  await waitForTurn(page, lastBulk)
  metrics.blocks = await page.evaluate(() => document.querySelectorAll('[data-testid="transcript"] [data-role]').length)

  // The initial window excludes the oldest message. Reaching its top loads
  // another page while keeping the same text at the same screen position.
  assert.equal(await transcript.getByText('BULK_1', { exact: true }).count(), 0)
  await transcript.getByTestId('history-top').waitFor()
  const firstUser = transcript.locator('[data-role="user"]').first()
  const { anchorId, anchorY } = await transcript.evaluate(el => {
    el.scrollTop = 0
    const a = el.querySelector('[data-role="user"]')
    const position = { anchorId: a.getAttribute('data-id'), anchorY: a.getBoundingClientRect().top }
    el.dispatchEvent(new WheelEvent('wheel', { deltaY: -100, bubbles: true }))
    return position
  })
  const atAnchor = transcript.locator(`[data-role="user"][data-id=${JSON.stringify(anchorId)}]`)
  await poll(async () => await firstUser.getAttribute('data-id') !== anchorId, 5000, 'timed out: the preceding history page')
  await afterLayout(page)
  assert.ok(Math.abs((await atAnchor.boundingBox()).y - anchorY) < 5, 'history prepend moved the reading anchor')
  // Explicitly request the rest before measuring the full-list scroll. Its
  // scrollTop must not be compared across a still-in-flight prepend.
  const older = transcript.getByTestId('history-top')
  async function loadRemaining() {
    for (let pages = 0; await older.count(); pages++) {
      assert.ok(pages < 20, 'history cursor did not finish')
      const oldFirst = await firstUser.getAttribute('data-id')
      await transcript.evaluate(el => {
        el.dispatchEvent(new WheelEvent('wheel', { deltaY: -100, bubbles: true }))
        el.scrollTop = 0
      })
      await poll(async () => !(await older.count()) || await firstUser.getAttribute('data-id') !== oldFirst, 5000, 'timed out: next earlier messages')
    }
  }
  await loadRemaining()
  assert.equal(await transcript.getByText('BULK_1', { exact: true }).count(), 1)
  await page.getByTestId('latest').click()
  await page.waitForFunction(() => { const el = document.querySelector('[data-testid="transcript"]'); return el && el.scrollHeight - el.scrollTop - el.clientHeight < 30 })

  // Scrolling the whole conversation, one step per frame.
  metrics.scroll = await page.evaluate(async (steps) => {
    const el = document.querySelector('[data-testid="transcript"]')
    const from = el.scrollTop
    const deltas = []
    let last = performance.now()
    for (let i = 1; i <= steps; i++) {
      await new Promise((r) => requestAnimationFrame(r))
      const now = performance.now()
      deltas.push(now - last)
      last = now
      el.scrollTop = from * (1 - i / steps)
    }
    deltas.sort((a, b) => a - b)
    const avg = deltas.reduce((a, b) => a + b, 0) / deltas.length
    return { from, avgFrameMs: +avg.toFixed(1), p95FrameMs: +deltas[Math.floor(deltas.length * 0.95)].toFixed(1), maxFrameMs: +deltas[deltas.length - 1].toFixed(1) }
  }, stress ? 120 : 30)
  assert.ok(metrics.scroll.p95FrameMs < 100, 'scrolling stalls: ' + JSON.stringify(metrics.scroll))

  // ---- following: scrolling up stops it, "Latest" resumes ----
  // Start with the same bounded window the daemon will publish on reset,
  // rather than comparing scrollTop across eviction of multiple old pages.
  await page.reload()
  await transcript.getByText(lastBulk, { exact: true }).waitFor()
  await waitForTurn(page, lastBulk)
  await page.waitForFunction(() => { const el = document.querySelector('[data-testid="transcript"]'); return el && el.scrollHeight - el.scrollTop - el.clientHeight < 30 })
  await transcript.hover()
  await page.mouse.wheel(0, -600)
  await page.getByTestId('latest').waitFor()
  // The wheel handler reveals Latest before Chromium applies its scroll.
  // Sample the reading line after the full gesture, not at the old bottom.
  await page.waitForFunction(() => {
    const el = document.querySelector('[data-testid="transcript"]')
    return el && el.scrollHeight - el.scrollTop - el.clientHeight >= 598
  })
  const readLine = await transcript.evaluate(el => {
    const top = el.getBoundingClientRect().top
    const row = Array.from(el.querySelectorAll('[data-role="user"]')).find(n => n.getBoundingClientRect().top >= top && n.getBoundingClientRect().top < top + el.clientHeight)
    return { id: row.dataset.id, y: row.getBoundingClientRect().top }
  })
  await wire.submit('AFTER_SCROLL')
  // Observe the new turn without scrolling it into view.
  await waitForTurn(page, 'AFTER_SCROLL')
  const still = (await transcript.locator(`[data-role="user"][data-id=${JSON.stringify(readLine.id)}]`).boundingBox()).y
  assert.ok(Math.abs(still - readLine.y) < 4, `reading line moved on new output (${readLine.y} → ${still})`)
  assert.ok(await page.getByTestId('latest').isVisible())
  await page.getByTestId('latest').click()
  await page.waitForFunction(() => {
    const el = document.querySelector('[data-testid="transcript"]')
    return el && el.scrollHeight - el.scrollTop - el.clientHeight < 30
  })
  await transcript.getByText('AFTER_SCROLL', { exact: true }).waitFor()
  await page.getByTestId('latest').waitFor({ state: 'hidden' })
  // Sending a message yourself returns to the end.
  await transcript.hover()
  await page.mouse.wheel(0, -900)
  await page.getByTestId('latest').waitFor()
  await send(page, 'BACK_DOWN')
  await transcript.getByText('BACK_DOWN', { exact: true }).waitFor()
  await waitForTurn(page, 'BACK_DOWN')
  await page.waitForFunction(() => {
    const el = document.querySelector('[data-testid="transcript"]')
    return el && el.scrollHeight - el.scrollTop - el.clientHeight < 30
  })

  // ---- themes and phone width ----
  metrics.longDesktop = await shot(page, 'transcript-desktop-long')
  await page.emulateMedia({ colorScheme: 'dark' })
  // A revision reset may have replaced the window since the follow test.
  await loadRemaining()
  // Scroll to the big output for a representative dark screenshot.
  await transcript.locator('[data-tool="bash"]', { hasText: 'fixture-big-output' }).last().scrollIntoViewIfNeeded()
  await waitForPalette(page, 'dark')
  await afterLayout(page)
  metrics.darkDesktop = await shot(page, 'transcript-desktop-dark')
  await page.setViewportSize({ width: 390, height: 844 })
  await afterLayout(page)
  metrics.darkMobile = await shot(page, 'transcript-mobile-dark')
  await page.emulateMedia({ colorScheme: 'light' })
  if (await page.getByTestId('latest').isVisible()) await page.getByTestId('latest').click()
  await waitForPalette(page, 'light')
  await afterLayout(page)
  metrics.lightMobile = await shot(page, 'transcript-mobile-light')
  // A wide code block scrolls inside itself, not the page.
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
  assert.ok(overflow <= 0, 'page wider than a phone: ' + overflow)

  // One oversized item must remain readable, without sending its body in
  // the initial window. Also exercise the real daemon's chunk byte offsets.
  const huge = 'chunk '.repeat(12000) + '最后一行'
  await wire.submit(huge)
  const deferred = transcript.getByTestId('history-deferred').first()
  await deferred.waitFor()
  assert.equal(await transcript.locator('[data-role="user"]', { hasText: '最后一行' }).count(), 0)
  await deferred.scrollIntoViewIfNeeded()
  await transcript.locator('[data-role="user"]', { hasText: '最后一行' }).waitFor()

  assert.deepEqual(errors, [])
  console.log('transcript metrics', JSON.stringify(metrics))
})

async function assertCodeCopy(page, pre, expected, touch = false) {
  const button = pre.getByTestId('code-copy')
  await button.waitFor({ state: 'visible' })
  assert.ok(await button.isEnabled(), 'Copy must be enabled')
  if (touch) {
    const visibleWithoutHover = await button.evaluate(el =>
      matchMedia('(hover: none)').matches && !el.matches(':hover') && el.checkVisibility({ opacityProperty: true }))
    assert.ok(visibleWithoutHover, 'Copy must be visible without hover on touch screens')
  }

  await page.context().grantPermissions(['clipboard-read', 'clipboard-write'], { origin: site.base })
  const sentinel = 'clipboard before code copy'
  await page.evaluate(value => navigator.clipboard.writeText(value), sentinel)
  if (touch) await button.tap()
  else await button.click()

  let actual
  await poll(async () => {
    actual = await page.evaluate(() => navigator.clipboard.readText())
    return actual !== sentinel
  }, 3000, 'Copy left the clipboard sentinel unchanged')
  assert.equal(actual, expected)
}

async function assertPreviewVisible(page, pre) {
  const transcriptBox = await page.getByTestId('transcript').boundingBox()
  const preview = await pre.boundingBox()
  assert.ok(preview.y >= transcriptBox.y && preview.y + preview.height <= transcriptBox.y + transcriptBox.height, 'folding lost the code preview')
}

for (const touch of [false, true]) {
  test('code-block copy preserves Python source on ' + (touch ? 'mobile tap' : 'desktop click'), async t => {
    const source = 'def greet(name):\n    msg = "Hi " + name\n\n    # ' + 'wide '.repeat(42) + '\n' + '    # comment\n'.repeat(59) + '    return msg\n'
    const viewport = touch ? { width: 390, height: 844 } : undefined
    let armed = false
    const { context, page, errors } = await site.open(viewport, {
      hasTouch: touch, isMobile: touch,
      routeRPC: () => ({
        response(f) {
          if (!armed || !f.result?.meta || !Array.isArray(f.result.items)) return
          f.result.items.push({ id: 'copy-python', role: 'assistant', text: '~~~python\n' + source + '~~~' })
          return f
        },
      }),
    })
    t.after(() => context.close())
    await page.getByTestId('composer-input').fill('Code copy fixture')
    const sendButton = page.getByTestId('send')
    if (touch) await sendButton.tap()
    else await sendButton.click()
    await page.getByText('Fixture prompt completed').first().waitFor()
    armed = true
    await page.reload()
    const pre = page.getByTestId('transcript').locator('pre', { hasText: 'def greet(name):' })
    await pre.waitFor({ timeout: 10000 })
    assert.equal(await pre.locator('[data-code-bar] span').textContent(), 'python')
    await assertCodeCopy(page, pre, source, touch)
    const fold = pre.locator('[data-code-fold]')
    await afterLayout(page)
    const header = pre.locator('[data-code-bar]')
    const before = await header.boundingBox()
    const footer = await fold.boundingBox()
    const checkFold = async () => {
      const style = await pre.evaluate(el => {
        const bar = el.querySelector('[data-code-bar]')
        const button = el.querySelector('[data-code-fold]')
        const label = document.createRange()
        label.selectNodeContents(button)
        const probe = document.createElement('span')
        probe.style.color = 'var(--mg-muted)'
        el.append(probe)
        const muted = getComputedStyle(probe).color
        probe.remove()
        return {
          left: label.getBoundingClientRect().left - bar.getBoundingClientRect().left,
          width: button.offsetWidth - bar.offsetWidth,
          divider: getComputedStyle(button).borderTop,
          rule: getComputedStyle(bar).borderBottom,
          muted,
          colors: [...el.querySelectorAll('[data-code-fold], [data-code-collapse]')].map(b => getComputedStyle(b).color),
        }
      })
      assert.ok(Math.abs(style.left) <= 1, 'fold label aligned with code')
      assert.equal(style.width, 0)
      assert.match(style.divider, /^1px solid /)
      assert.equal(style.divider, style.rule)
      return style
    }
    const closed = await checkFold()
    assert.deepEqual(closed.colors, [closed.muted])
    assert.ok(footer.height >= 32 && footer.y > before.y + before.height, 'expand at the cutoff')
    const code = pre.locator('code')
    const pos = await code.boundingBox()
    const x = footer.x + 32, y = pos.y + pos.height / 2
    if (touch) {
      const cdp = await context.newCDPSession(page)
      const drag = (type, dy) => cdp.send('Input.dispatchTouchEvent', { type, touchPoints: dy == null ? [] : [{ x, y: y + dy }] })
      await drag('touchStart', 0)
      await drag('touchMove', -50)
      await drag('touchMove', -100)
      await drag('touchEnd')
      await cdp.detach()
    } else {
      await page.mouse.move(x, y)
      await page.mouse.wheel(0, 120)
    }
    await poll(() => code.evaluate(el => el.scrollTop > 0), 2000, 'the folded code did not scroll internally')
    if (touch) await code.evaluate(el => { el.scrollTop = el.scrollHeight })
    else await code.press('End')
    await poll(() => code.evaluate(el => Math.abs(el.scrollHeight - el.scrollTop - el.clientHeight) < 1), 2000, 'last line unreachable')
    if (!touch) {
      await code.press('Home')
      await poll(() => code.evaluate(el => el.scrollTop === 0), 2000, 'first line unreachable')
    }
    await afterLayout(page)
    assert.equal(await page.getByTestId('latest').count(), 0, 'scrolling the preview stopped following the transcript')
    assert.equal((await header.boundingBox()).y, before.y, 'scrolling code moved the header')
    assert.equal((await fold.boundingBox()).y, footer.y, 'scrolling code moved the footer')
    assert.equal(await fold.innerText(), 'Show 46 more lines')
    assert.equal(await fold.getAttribute('aria-expanded'), 'false')
    await pre.evaluate(el => { el.scrollLeft = el.scrollWidth })
    assert.ok(await pre.evaluate(el => el.scrollLeft > 0))
    assert.equal((await fold.boundingBox()).x, footer.x, 'wide code moved the fold button')
    assert.equal((await header.boundingBox()).x, before.x, 'wide code moved Copy')
    if (touch) await fold.tap()
    else await fold.click()
    await afterLayout(page)
    assert.equal(await fold.getAttribute('aria-expanded'), 'true')
    assert.ok(Math.abs((await header.boundingBox()).y - before.y) <= 1, 'expanding at Latest moved the code header')
    const open = await checkFold()
    assert.deepEqual(open.colors, [open.muted, open.muted])
    await fold.scrollIntoViewIfNeeded()
    await afterLayout(page)
    assert.ok((await header.boundingBox()).y < 0, 'the reader reached the end of the long block')
    if (touch) await fold.tap()
    else await fold.click()
    await afterLayout(page)
    assert.equal(await fold.getAttribute('aria-expanded'), 'false')
    await assertPreviewVisible(page, pre)
    if (!touch) {
      const previewHeader = await header.boundingBox()
      await fold.press('Enter')
      await afterLayout(page)
      assert.equal(await fold.getAttribute('aria-expanded'), 'true')
      assert.ok(Math.abs((await header.boundingBox()).y - previewHeader.y) <= 1, 'keyboard expansion moved the code header')
      await header.locator('[data-code-collapse]').click()
      await afterLayout(page)
      assert.equal(await fold.getAttribute('aria-expanded'), 'false')
      await assertPreviewVisible(page, pre)
    }
    assert.deepEqual(errors, [])
  })
}

test('phone: a tool-heavy live run keeps its first prompt reachable after reload', async t => {
  const { context, page, errors } = await site.open({ width: 390, height: 844 }, { hasTouch: true, isMobile: true })
  t.after(() => context.close())
  const transcript = page.getByTestId('transcript')
  const prompt = transcript.locator('[data-role="user"]').filter({ hasText: '/controller-hold' })
  await page.getByTestId('composer-input').fill('/controller-hold')
  await page.getByTestId('send').tap()
  await prompt.waitFor()
  const root = process.env.MOGU_E2E
  assert.match(root, /^\/tmp\/mogu-e2e\.\w+$/)
  const commands = (await readFile(join(root, 'wire.jsonl'), 'utf8')).split('\n').slice(0, -1)
  const { pid } = commands.filter(line => line.includes('/controller-hold')).map(line => JSON.parse(line))
    .findLast(row => row.command?.message === '/controller-hold')
  assert.ok(Number.isInteger(pid))
  // Roll the native live window without ending the run. A fresh subscription
  // lands inside one folded tool group, several history pages from the prompt.
  const messages = Array.from({ length: 8 }, (_, batch) => ({
    role: 'assistant', stopReason: 'toolUse',
    content: Array.from({ length: batch === 7 ? 1 : 73 }, (_, i) => ({
      type: 'toolCall', name: 'read', id: 'live-' + (batch * 73 + i), arguments: {},
    })),
  }))
  messages.push({ role: 'assistant', content: [{ type: 'text', text: 'A long reply.\n\n'.repeat(80) + 'Still streaming' }] })
  await appendFile(join(root, 'control-' + pid + '.jsonl'), messages.map(message => JSON.stringify({ type: 'message_end', message }) + '\n').join(''))
  const tail = transcript.getByText('Still streaming', { exact: true })
  await tail.waitFor()
  await page.reload()
  await tail.waitFor()
  await page.getByTestId('stop').waitFor()
  const earlier = transcript.getByTestId('history-top')
  await earlier.waitFor()
  assert.equal(await prompt.count(), 0, 'expected a bounded initial page')
  const firstBlock = transcript.locator('[data-history-block]').first()
  const before = await firstBlock.getAttribute('data-item-index')
  await earlier.getByRole('button', { name: 'Load earlier messages' }).tap({ timeout: 5000 })
  await poll(async () => await firstBlock.getAttribute('data-item-index') !== before, 5000, 'manual page did not advance')
  await afterLayout(page)
  assert.equal(await page.getByTestId('latest').count(), 1, 'requesting a page should stop following the tail')
  for (let i = 0; i < 4 && await earlier.count(); i++) {
    const base = await firstBlock.getAttribute('data-item-index')
    await transcript.evaluate(el => { el.scrollTop = 0 })
    await poll(async () => !(await earlier.count()) ||
      await firstBlock.getAttribute('data-item-index') !== base, 5000, 'missing preceding page')
  }
  await earlier.waitFor({ state: 'detached' })
  assert.equal(await prompt.count(), 1)
  assert.equal(await transcript.locator('[data-history-block]').first().locator('[data-role="user"]').count(), 1)
  assert.equal(await transcript.locator('[data-testid="tool-group"][data-count="512"]').count(), 1)
  assert.equal(await tail.count(), 1)
  assert.ok(await page.getByTestId('stop').isVisible())
  await page.getByTestId('stop').click()
  await page.getByTestId('stop').waitFor({ state: 'hidden' })
  assert.deepEqual(errors, [])
})

test('a bounded resubscription follows layout growth but respects a reader moving during sync', async () => {
  let subscriptions = 0
  const { context, page, errors } = await site.open({ width: 1100, height: 760 }, {
    onSocket: ws => ws.on('framesent', ({ payload }) => {
      if (JSON.parse(payload).method === 'session.subscribe') subscriptions++
    }),
  })
  try {
    await send(page, 'Window replacement fixture')
    await waitForTurn(page, 'Window replacement fixture')
    // Release real subscription replies inside the browser so layout and
    // snapshot installation can happen before the next ResizeObserver delivery.
    await page.addInitScript(() => {
      let snapshot, start = 0
      const row = i => ({ id: 'line-' + i, role: 'user', text: 'Line ' + i })
      window.__onRPCSocket = push => {
        window.resetWindow = () => push({ event: 'session.patch', data: {
          session: snapshot.meta.session, revision: ++snapshot.revision, windowReset: true,
        } })
        window.appendLine = () => push({ event: 'session.patch', data: {
          session: snapshot.meta.session, revision: ++snapshot.revision, items: { start, items: [row(start++)] },
        } })
      }
      window.__routeRPC = async (_, direction, payload) => {
        if (direction !== 'response') return
        const f = JSON.parse(payload)
        if (!f.result?.meta || !Array.isArray(f.result.items)) return
        if (snapshot) await new Promise(resolve => { window.releaseWindow = resolve })
        snapshot ??= f.result
        snapshot.itemBase = start ? start - 40 : 0
        start = snapshot.itemBase + 44
        snapshot.items = Array.from({ length: 44 }, (_, i) => row(snapshot.itemBase + i))
        return JSON.stringify({ id: f.id, result: snapshot })
      }
    })
    await page.reload()
    const transcript = page.getByTestId('transcript')
    const latest = page.getByTestId('latest')
    const line = i => transcript.locator(`[data-id="line-${i}"]`)
    const inView = async i => {
      await line(i).waitFor()
      await poll(() => line(i).evaluate(row => {
        const port = row.closest('[data-testid="transcript"]').getBoundingClientRect()
        const box = row.getBoundingClientRect()
        return box.top >= port.top && box.bottom <= port.bottom
      }), 3000, `line ${i} outside the transcript viewport`)
    }
    async function reset() {
      await page.evaluate(() => { delete window.releaseWindow; window.resetWindow() })
      await page.waitForFunction(() => !!window.releaseWindow)
    }
    await inView(43)
    await reset()
    const gap = await transcript.evaluate(el => {
      el.firstElementChild.style.paddingBottom = '64px'
      const distance = el.scrollHeight - el.scrollTop - el.clientHeight
      window.releaseWindow()
      return distance
    })
    assert.ok(gap > 24, `expected transient content growth, got ${gap}px`)
    await inView(47)
    await latest.waitFor({ state: 'hidden' })

    await reset()
    await transcript.hover()
    await page.mouse.wheel(0, -520)
    await latest.waitFor()
    await page.waitForFunction(() => {
      const el = document.querySelector('[data-testid="transcript"]')
      return el.scrollHeight - el.scrollTop - el.clientHeight >= 518
    })
    const { id, y } = await transcript.evaluate(el => {
      const port = el.getBoundingClientRect()
      const row = [...el.querySelectorAll('[data-role="user"]')].find(node => {
        const box = node.getBoundingClientRect()
        return box.top >= port.top && box.bottom <= port.bottom && box.height > 0
      })
      return { id: row.dataset.id, y: row.getBoundingClientRect().top }
    })
    const reading = transcript.locator(`[data-id="${id}"]`)
    for (const last of [51, 55]) {
      await page.evaluate(() => window.releaseWindow())
      await line(last).waitFor()
      assert.ok(Math.abs((await reading.boundingBox()).y - y) < 4, 'replacement moved the reading line')
      assert.ok(await latest.isVisible())
      if (last === 51) await reset() // already reading before this request
    }
    await latest.click()
    await inView(55)
    await page.evaluate(() => window.appendLine())
    await inView(56)
    await latest.waitFor({ state: 'hidden' })
    assert.equal(subscriptions, 5) // initial send, reload and three resets
    assert.deepEqual(errors, [])
  } finally { await context.close() }
})

test('a code fold click survives a streaming Markdown patch', async (t) => {
  let armed = false, session, revision
  const item = { id: 'stream-code', role: 'assistant', running: true,
    text: '~~~python\n' + Array.from({ length: 27 }, (_, i) => `print(${i + 1})\n`).join('') }
  const { context, page, errors } = await site.open({ width: 1100, height: 760 }, {
    routeRPC: () => ({
      response(f) {
        if (!armed || !f.result?.meta || !Array.isArray(f.result.items)) return
        session = f.result.meta.session
        revision = f.result.revision
        f.result.itemBase = 0
        f.result.items = [{ id: 'question', role: 'user', text: 'Show Python' }, item]
        return f
      },
    }),
  })
  t.after(() => context.close())
  await send(page, 'Streaming code fixture')
  await waitForTurn(page, 'Streaming code fixture')
  await page.addInitScript(() => { window.__onRPCSocket = push => { window.pushRPC = push } })
  armed = true
  await page.reload()
  const append = text => page.evaluate(data => window.pushRPC({ event: 'session.patch', data }), {
    session, revision: ++revision, deltas: [{ index: 1, id: item.id, text }],
  })
  const pre = page.getByTestId('transcript').locator('pre', { hasText: 'print(1)' })
  const fold = pre.locator('[data-code-fold]')
  const code = pre.locator('code')
  await fold.filter({ hasText: /\b9\b/ }).hover()
  await code.evaluate(el => { el.scrollTop = 80 })
  await page.mouse.down()
  await append('print(28)\n')
  await fold.filter({ hasText: /\b10\b/ }).waitFor()
  assert.equal(await code.evaluate(el => el.scrollTop), 80, 'streaming reset the preview scroll position')
  assert.equal(await fold.getAttribute('aria-expanded'), 'false')
  await page.mouse.up()
  await afterLayout(page)
  assert.equal(await fold.getAttribute('aria-expanded'), 'true')
  await code.filter({ hasText: 'print(28)' }).waitFor()
  await append('print(29)\n')
  await code.filter({ hasText: 'print(29)' }).waitFor()
  assert.equal(await fold.getAttribute('aria-expanded'), 'true')

  // The last patch replaces the running item and closes the fence.
  await pre.locator('[data-code-collapse]').click()
  await fold.hover()
  await code.evaluate(el => { el.scrollTop = 100 })
  await page.mouse.down()
  const finished = { ...item, running: false, text: item.text + 'print(28)\nprint(29)\nprint(30)\n~~~' }
  await page.evaluate(data => window.pushRPC({ event: 'session.patch', data }), {
    session, revision: ++revision, items: { start: 1, items: [finished] },
  })
  await fold.filter({ hasText: /\b12\b/ }).waitFor()
  assert.equal(await code.evaluate(el => el.scrollTop), 100, 'completion reset the preview scroll position')
  await page.mouse.up()
  await code.filter({ hasText: 'print(30)' }).waitFor()
  assert.equal(await fold.getAttribute('aria-expanded'), 'true')
  assert.deepEqual(errors, [])
})

test('appending live rows preserves each scroll step before and after scroll events', async () => {
  let armed = false, stream
  const { context, page, errors } = await site.open({ width: 1100, height: 760 }, {
    routeRPC: () => ({
      response(f) {
        if (!armed || !f.result?.meta || !Array.isArray(f.result.items)) return
        stream = { session: f.result.meta.session, revision: f.result.revision, start: 44 }
        f.result.itemBase = 0
        f.result.items = Array.from({ length: stream.start }, (_, i) => ({ id: 'line-' + i, role: 'user', text: 'Line ' + i }))
        return f
      },
    }),
  })
  try {
    await send(page, 'Live scrolling fixture')
    await waitForTurn(page, 'Live scrolling fixture')
    await page.addInitScript(() => {
      window.__onRPCSocket = push => { window.pushRPC = push }
    })
    armed = true
    await page.reload()
    const transcript = page.getByTestId('transcript')
    await transcript.getByText('Line 43').waitFor()
    const line = transcript.locator('[data-id="line-10"]')
    await line.evaluate(async (row, { session, revision, start }) => {
      await document.fonts.ready
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
      const el = row.closest('[data-testid="transcript"]')
      el.dispatchEvent(new WheelEvent('wheel', { deltaY: -300, bubbles: true }))
      el.scrollTop += row.getBoundingClientRect().top - el.getBoundingClientRect().top - 200
      window.appendLine = () => {
        const item = { id: 'line-' + start, role: 'user', text: 'Line ' + start }
        window.pushRPC({ event: 'session.patch', data: { session, revision: ++revision, items: { start: start++, items: [item] } } })
      }
      el.addEventListener('wheel', window.appendLine, { passive: true })
    }, stream)
    await page.getByTestId('latest').waitFor()
    await transcript.hover()
    const settledY = () => line.evaluate(async row => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
      return row.getBoundingClientRect().top
    })
    // Measure the reading line, not scrollTop: lazy rows above it can change height.
    let y = await settledY()
    let count = stream.start
    const steps = [-12, -12, -12, 12, 12, 12]
    const moved = []
    for (const step of steps) {
      await page.mouse.wheel(0, step)
      await transcript.locator('[data-id="line-' + count++ + '"]').waitFor({ state: 'attached' })
      const next = await settledY()
      moved.push(y - next)
      y = next
    }
    // Force a patch between the scroll position changing and Chromium dispatching scroll.
    const expected = await line.evaluate(row => {
      row.closest('[data-testid="transcript"]').scrollTop -= 12
      const y = row.getBoundingClientRect().top
      window.appendLine()
      return y
    })
    assert.equal(expected, y + 12)
    await transcript.locator('[data-id="line-' + count + '"]').waitFor({ state: 'attached' })
    assert.equal(await settledY(), expected, 'append restored the pre-scroll reading position')
    assert.deepEqual(moved, steps, 'wheel step lost during append')

    // The empty screen unmounts the transcript, not the session.
    const current = page.locator('[data-testid="active-row"] [data-active="true"]')
    const title = await current.getByTestId('active-title').innerText()
    const reopen = async () => {
      await page.getByTestId('new-session').click()
      await transcript.waitFor({ state: 'detached' })
      await page.getByTestId('active-title').filter({ hasText: title }).click()
      await line.waitFor({ state: 'attached' })
    }
    await reopen()
    assert.ok(Math.abs(await settledY() - expected) <= 1, 'remount moved the reading line')
    await page.getByTestId('latest').click()
    await afterLayout(page)
    await reopen()
    await settledY()
    assert.equal(await page.getByTestId('latest').count(), 0)
    assert.ok(await transcript.evaluate(el => el.scrollHeight - el.clientHeight - el.scrollTop <= 1))
    assert.deepEqual(errors, [])
  } finally { await context.close() }
})

// Keep wire timing deterministic while exercising the actual scroll container,
// lazy wrappers, byte decoder and Vue DOM replacement.
test('nearby history reads are serial, anchored and retry only on request', async () => {
  const context = await site.browser.newContext({ viewport: { width: 1100, height: 760 }, locale: 'en-US' })
  try {
    const reads = []
    const inputs = [20, 21].map(i => ({ id: 'big-' + i, role: 'user', text: 'expanded line\n'.repeat(60) }))
    const bytes = inputs.map(item => Buffer.from(JSON.stringify(item)))
    let armed = false
    await routeRPC(context, site.base, () => ({
      request(f) {
        if (!armed || f.method !== 'session.itemChunk') return
        const { index, revision } = f.params
        const b = bytes[index - 20]
        return new Promise(resolve => reads.push({ index, answer: ok => resolve(ok
          ? { id: f.id, result: { revision, data: b.toString('base64'), next: b.length, done: true } }
          : { id: f.id, error: { code: 'unavailable', message: 'fixture failure' } }) }))
      },
      response(f) {
        if (armed && f.result?.meta && Array.isArray(f.result.items)) {
          f.result.itemBase = 0
          f.result.items = Array.from({ length: 100 }, (_, i) => [20, 21].includes(i)
            ? { id: inputs[i - 20].id, role: 'user', deferredBytes: bytes[i - 20].length }
            : { id: 'anchor-' + i, role: 'user', text: 'Reading line ' + i })
          f.result.items.splice(75, 4,
            { id: 'wide', role: 'assistant', text: 'Wrapping text before the reading point. '.repeat(25) },
            { id: 'card1', role: 'tool', toolName: 'read', hasResult: true },
            { id: 'card2', role: 'tool', toolName: 'read', hasResult: true },
            { id: 'reading', role: 'assistant', text: 'Reading inside a turn.\n\nAnother paragraph.' })
          f.result.items.push({ id: 'notice', role: 'custom', text: 'Notice' }, { id: 'summary', role: 'system', text: 'Summary' })
          return f
        }
      },
    }))
    const page = await context.newPage()
    await pairPage(page, site.base)
    await send(page, 'Viewport history fixture')
    await waitForTurn(page, 'Viewport history fixture')
    armed = true
    await page.reload()
    const transcript = page.getByTestId('transcript')
    await transcript.getByText('Reading line 99').waitFor()
    await page.waitForTimeout(750)
    assert.deepEqual(reads, [], 'offscreen stubs were fetched')
    const gap = await transcript.evaluate(el => el.querySelector('[data-id="summary"]').getBoundingClientRect().top -
      el.querySelector('[data-id="notice"]').getBoundingClientRect().bottom)
    assert.equal(gap, 24, 'adjacent live row margins should collapse')
    const anchor = transcript.locator('[data-id="anchor-22"]')
    const align = async (el, offset) => {
      const root = el.closest('[data-testid="transcript"]')
      root.dispatchEvent(new WheelEvent('wheel', { deltaY: -300, bubbles: true }))
      root.scrollTop += el.getBoundingClientRect().top - root.getBoundingClientRect().top - offset
    }
    await anchor.evaluate(align, 180)
    await poll(() => reads.length === 1, 5000, 'timed out: first visible stub')
    assert.equal(reads[0].index, 21, 'nearest to viewport center first')
    await shot(page, 'transcript-history-skeleton')
    await page.emulateMedia({ colorScheme: 'dark' })
    await waitForPalette(page, 'dark')
    await shot(page, 'transcript-history-skeleton-dark')
    await anchor.evaluate(align, -2)
    await page.waitForTimeout(500)
    assert.equal(reads.length, 1, 'parallel chunk requests')
    const y = (await anchor.boundingBox()).y
    reads[0].answer(true)
    await transcript.locator('[data-role="user"][data-id="big-21"]').waitFor({ state: 'attached' })
    await afterLayout(page)
    assert.ok(Math.abs((await anchor.boundingBox()).y - y) < 4, 'chunk replacement moved the reading line')
    await transcript.locator('[data-history-index="20"]').evaluate(align, 100)
    await poll(() => reads.length === 2, 5000, 'timed out: second nearby stub')
    assert.equal(reads[1].index, 20)
    reads[1].answer(false)
    const retry = transcript.getByRole('button', { name: 'Retry loading message' })
    await retry.waitFor()
    await page.waitForTimeout(750)
    assert.equal(reads.length, 2, 'failed stub retried without a click')
    await retry.click()
    await poll(() => reads.length === 3, 5000, 'timed out: explicit retry')
    reads[2].answer(true)
    await transcript.getByTestId('history-deferred').waitFor({ state: 'detached' })

    // Keep the visible sub-block, not the top of its much taller turn.
    const reading = transcript.locator('[data-history-part="text:reading"]')
    await reading.evaluate(align, -8)
    await afterLayout(page)
    const offset = () => reading.evaluate(row => row.getBoundingClientRect().top -
      row.closest('[data-testid="transcript"]').getBoundingClientRect().top)
    const before = await offset()
    await transcript.getByTestId('tool-group-toggle').evaluate(el => el.click())
    await transcript.getByTestId('tool-group-body').waitFor({ state: 'attached' })
    await afterLayout(page)
    assert.ok(Math.abs(await offset() - before) < 4, 'opening calls moved the visible reply')
    await page.setViewportSize({ width: 880, height: 680 })
    await afterLayout(page)
    assert.ok(Math.abs(await offset() - before) < 4, 'reflow moved the visible reply')
  } finally { await context.close() }
})

test('the composer lines up with the messages; the run state stays above it', async () => {
  const { context, page, errors } = await site.open()
  const shots = []
  const transcript = page.getByTestId('transcript')
  await page.getByTestId('empty-session').waitFor()
  await sendSettled(page, 'hi')
  // Restore the full 40-line fixture so the layout check still exercises a scrollbar.
  await transcript.locator('pre', { hasText: 'SCROLL_LINE_0' }).first().locator('[data-code-fold]').click()
  await send(page, '/mogu-big')
  await page.getByText('bash fixture done').waitFor({ timeout: 15000 })
  await page.getByTestId('stop').waitFor({ state: 'detached' })
  await afterLayout(page)
  // The transcript overflows: its scroll bar is there.
  assert.ok(await transcript.evaluate((el) => el.scrollHeight > el.clientHeight + 100), 'no overflow')

  assertColumnsAligned(await contentColumns(page), 'desktop')
  // The idle run state is above the composer, in the same column.
  const idle = await contentColumns(page)
  if (idle.working) assert.ok(Math.abs(idle.working.left - idle.composer.left) <= 1, 'run state not in the column ' + JSON.stringify(idle))
  shots.push(await shot(page, 'layout-desktop'))

  // With the details pane open.
  const big = transcript.locator('[data-testid="tool-card"][data-tool="bash"]', { hasText: 'fixture-big-output' }).last()
  await big.getByTestId('tool-view').click()
  await page.getByTestId('tool-detail-output').waitFor()
  await afterLayout(page)
  assertColumnsAligned(await contentColumns(page), 'details pane open')
  shots.push(await shot(page, 'layout-desktop-details'))
  await page.keyboard.press('Escape')
  await page.getByTestId('tool-detail-output').waitFor({ state: 'hidden' })

  // The run state does not scroll with the messages.
  await send(page, '/mogu-stream-until-abort')
  const working = page.locator('[data-testid="working"][data-state="spin"]')
  await working.waitFor({ timeout: 10000 })
  await page.getByText('slow2').first().waitFor({ timeout: 10000 })
  const before = await working.boundingBox()
  const input = await page.getByTestId('composer-input').boundingBox()
  assert.ok(before && input && before.y + before.height <= input.y, 'run state not above the input')
  await transcript.hover()
  const scrollTop = await transcript.evaluate(el => el.scrollTop)
  assert.ok(scrollTop > 0, 'expected room to scroll up')
  await page.mouse.wheel(0, -800)
  await page.getByTestId('latest').waitFor()
  await page.waitForFunction(top => {
    const el = document.querySelector('[data-testid="transcript"]')
    return el.scrollTop <= Math.max(0, top - 800) + 2
  }, scrollTop)
  const after = await working.boundingBox()
  assert.ok(after && Math.abs(after.y - before.y) < 1, `the run state moved: ${before.y} → ${after?.y}`)
  assertColumnsAligned(await contentColumns(page), 'while working')
  shots.push(await shot(page, 'layout-desktop-working'))
  await page.getByTestId('stop').click()
  await page.getByTestId('stop').waitFor({ state: 'hidden', timeout: 10000 })

  // A medium window and a phone, light and dark.
  await page.setViewportSize({ width: 900, height: 800 })
  await afterLayout(page)
  assertColumnsAligned(await contentColumns(page), '900 wide')
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.setViewportSize({ width: 390, height: 844 })
  if (await page.getByTestId('latest').isVisible()) await page.getByTestId('latest').click()
  await waitForPalette(page, 'dark')
  await afterLayout(page)
  assertColumnsAligned(await contentColumns(page), 'phone')
  shots.push(await shot(page, 'layout-mobile-dark'))
  await page.emulateMedia({ colorScheme: 'light' })
  await waitForPalette(page, 'light')
  shots.push(await shot(page, 'layout-mobile-light'))

  assert.deepEqual(errors, [])
  console.log('screenshots', shots.join(' '))
  await context.close()
})
