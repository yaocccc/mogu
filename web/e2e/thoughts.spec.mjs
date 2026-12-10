// Showing and hiding the model's thinking (/thoughts and the Appearance
// setting). With thinking hidden, tool calls of several assistant messages
// that only thinking separated form one group. The fake Pi has no run with
// several thinking messages, so the second part adds one to the snapshots
// the page receives (a WebSocket route in the browser); nothing is changed
// in the daemon or its files. Run with: bash scripts/e2e.sh e2e/thoughts.spec.mjs
import { after, before, test } from 'node:test'
import assert from 'node:assert/strict'
import { closeSettings, connectURL, env, launch, open, send, serve, shot } from './helpers.mjs'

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

/** An extra run: thinking, a read, thinking, a bash and an edit, thinking only. */
const EXTRA = [
  { id: 'x-user', role: 'user', text: 'MERGE_FIXTURE' },
  { id: 'x-a1', role: 'assistant', thinking: 'EXTRA_THOUGHT_ONE', messageIndex: 901 },
  { id: 'x-t1', role: 'tool', toolName: 'read', toolId: 'x-t1', arguments: { path: 'a.txt' }, text: 'A', messageIndex: 901, hasResult: true },
  { id: 'x-a2', role: 'assistant', thinking: 'EXTRA_THOUGHT_TWO', messageIndex: 902 },
  { id: 'x-t2', role: 'tool', toolName: 'bash', toolId: 'x-t2', arguments: { command: 'echo b' }, text: 'B', messageIndex: 902, hasResult: true },
  { id: 'x-t3', role: 'tool', toolName: 'edit', toolId: 'x-t3', arguments: { path: 'c.txt', oldText: 'c', newText: 'C' }, messageIndex: 902, hasResult: true },
  { id: 'x-a3', role: 'assistant', thinking: 'EXTRA_THOUGHT_ONLY', messageIndex: 903 },
  { id: 'x-a4', role: 'assistant', text: 'MERGE_REPLY_END', messageIndex: 904 },
]

async function until(fn, ms = 4000, what = 'condition') {
  const end = Date.now() + ms
  for (;;) {
    const v = await fn()
    if (v) return v
    if (Date.now() > end) throw new Error('timed out waiting for ' + what)
    await new Promise((r) => setTimeout(r, 50))
  }
}

const thinkingCount = (page) => page.getByTestId('transcript').locator('[data-role="thinking"]').count()
const groupCounts = (page) =>
  page.getByTestId('transcript').locator('[data-testid="tool-group"]').evaluateAll((els) => els.map((e) => e.dataset.count))

async function typeCommand(page, text) {
  await send(page, text)
  await page.waitForTimeout(150)
}

/** No single-line label in the transcript wraps: each fits one line box. */
async function wrappedLabels(page) {
  return page.evaluate(() => {
    const sel = ['[data-testid="thinking-toggle"] > span', '[data-testid="tool-group-toggle"] > span', '[data-testid="tool-toggle"] > span', '[data-testid="tool-failed"]', '[data-testid="queued-label"]', '[data-testid="working"] span']
    const bad = []
    for (const el of document.querySelectorAll(sel.join(','))) {
      const r = el.getBoundingClientRect()
      if (!r.height || !el.textContent.trim()) continue
      const line = parseFloat(getComputedStyle(el).lineHeight) || parseFloat(getComputedStyle(el).fontSize) * 1.5
      if (r.height > line * 1.6) bad.push(el.textContent.trim().slice(0, 30) + ' ' + Math.round(r.height))
    }
    return bad
  })
}

test('/thoughts and the setting hide thinking, persist, and keep labels on one line', async () => {
  const { context, page, errors } = await open(browser, server.base)
  try {
    await send(page, 'hi')
    await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
    const transcript = page.getByTestId('transcript')
    // Shown by default: the history has THINKING_VISIBLE_MARKER.
    assert.ok((await thinkingCount(page)) >= 1)
    await transcript.getByTestId('thinking-toggle').first().click()
    await transcript.getByText('THINKING_VISIBLE_MARKER').waitFor()
    await shot(page, 'thoughts-shown-desktop')

    // /thoughts in the completion list, described apart from /thinking.
    const input = page.getByTestId('composer-input')
    await input.fill('/thou')
    const item = page.locator('[data-testid="completion"] [role="option"]', { hasText: '/thoughts' }).first()
    await item.waitFor({ timeout: 5000 })
    assert.match(await item.innerText(), /thinking/i)
    await input.fill('')

    await typeCommand(page, '/thoughts off')
    assert.equal(await thinkingCount(page), 0)
    assert.equal(await transcript.getByText('THINKING_VISIBLE_MARKER').count(), 0)
    assert.ok(await page.getByText('Thinking hidden').first().isVisible())
    await shot(page, 'thoughts-hidden-desktop')

    // A reload keeps it.
    await page.reload()
    await page.getByTestId('composer-input').waitFor({ timeout: 15000 })
    // A reload starts on the New session: open the session from RECENTS.
    await page.getByTestId('history-row').first().getByTestId('session-entry').click()
    await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
    assert.equal(await thinkingCount(page), 0)

    // The setting shows the same state; a click saves at once and closing keeps it.
    await page.getByTestId('open-settings').click()
    const row = page.getByTestId('setting-thinking')
    await row.waitFor()
    assert.equal(await row.getByRole('radio', { name: 'Hide' }).getAttribute('aria-checked'), 'true')
    await row.getByRole('radio', { name: 'Show' }).click()
    await until(async () => (await thinkingCount(page)) >= 1, 4000, 'the setting to show thinking')
    assert.equal(await page.evaluate(() => localStorage.getItem('mogu.web.v1:pref:showThinking')), 'true')
    await closeSettings(page)
    assert.ok((await thinkingCount(page)) >= 1, 'closing the settings kept thinking shown')
    // Without an argument it toggles. (Enter first accepts the completion,
    // as for every command; the second Enter runs it.)
    const bare = async () => {
      const box = page.getByTestId('composer-input')
      await box.click()
      await box.fill('/thoughts')
      await box.press('Enter')
      if (await page.getByTestId('completion').count()) await box.press('Enter')
      if ((await box.inputValue()).trim()) await box.press('Enter')
    }
    await bare()
    await until(async () => (await thinkingCount(page)) === 0, 4000, '/thoughts to hide')
    await bare()
    await until(async () => (await thinkingCount(page)) >= 1, 4000, '/thoughts to show')

    // Narrow: the labels stay on one line, with the details pane open too.
    await page.setViewportSize({ width: 390, height: 844 })
    await send(page, '/mogu-slow')
    await transcript.locator('[data-role="thinking"]').first().waitFor()
    assert.deepEqual(await wrappedLabels(page), [])
    await shot(page, 'thoughts-shown-phone')
    await page.setViewportSize({ width: 1100, height: 900 })
    const view = transcript.getByTestId('tool-view').first()
    if (await view.count()) {
      await transcript.getByTestId('tool-group-toggle').first().click().catch(() => {})
      await transcript.getByTestId('tool-view').first().click()
      await page.getByTestId('inspector').waitFor({ timeout: 5000 }).catch(() => {})
      assert.deepEqual(await wrappedLabels(page), [])
    }
    assert.deepEqual(errors, [])
  } finally {
    await context.close()
  }
})

test('hidden thinking joins the tool calls it separated into one group', async () => {
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1, locale: 'en-US' })
  try {
    // Once armed (after the run has ended), add EXTRA at the end of the
    // snapshot the page gets when it subscribes again: an idle session gets
    // no patches that could disagree with it.
    let armed = false
    await context.routeWebSocket(/\/ws/, (ws) => {
      const upstream = ws.connectToServer()
      ws.onMessage((m) => upstream.send(m))
      upstream.onMessage((m) => {
        try {
          const f = JSON.parse(String(m))
          const snap = f.result && typeof f.result === 'object' && Array.isArray(f.result.items) && 'revision' in f.result ? f.result : null
          if (armed && snap && !snap.meta?.busy && snap.items.some((i) => i.role === 'user')) {
            snap.items.push(...EXTRA)
            return ws.send(JSON.stringify(f))
          }
        } catch {}
        ws.send(m)
      })
    })
    const page = await context.newPage()
    const errors = []
    page.on('pageerror', (e) => errors.push(String(e)))
    await page.goto(connectURL(server.base))
    await page.getByTestId('composer-input').waitFor({ timeout: 15000 })
    await send(page, 'hi merge')
    await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
    await page.waitForTimeout(500)
    armed = true
    await page.reload()
    await page.getByTestId('history-row').first().getByTestId('session-entry').click()
    await page.getByText('MERGE_REPLY_END').first().waitFor({ timeout: 15000 })
    const transcript = page.getByTestId('transcript')
    const before = await groupCounts(page)
    assert.ok(before.includes('1') && before.includes('2'), 'shown: grouped by message ' + before)
    assert.ok((await thinkingCount(page)) >= 3)
    await transcript.getByText('MERGE_REPLY_END').scrollIntoViewIfNeeded()
    await shot(page, 'thoughts-merge-shown')

    await typeCommand(page, '/thoughts off')
    await until(async () => (await groupCounts(page)).includes('3'), 4000, 'the merged group')
    const after = await groupCounts(page)
    assert.ok(after.includes('3'), 'hidden: one group of 3 calls ' + after)
    assert.ok(!after.includes('1') || after.filter((c) => c === '1').length < before.filter((c) => c === '1').length)
    assert.equal(await thinkingCount(page), 0)
    assert.equal(await transcript.getByText('EXTRA_THOUGHT_ONLY').count(), 0)
    const merged = transcript.locator('[data-testid="tool-group"][data-count="3"]').first()
    assert.match(await merged.getByTestId('tool-group-toggle').innerText(), /3 calls/)
    assert.match(await merged.getByTestId('tool-group-counts').innerText(), /1 read · 1 bash · 1 edit/)
    // Folded by default; opens on click and lists all three cards.
    assert.equal(await merged.getByTestId('tool-card').count(), 0)
    await merged.getByTestId('tool-group-toggle').click()
    assert.equal(await merged.getByTestId('tool-card').count(), 3)
    await merged.scrollIntoViewIfNeeded()
    await shot(page, 'thoughts-merge-hidden')
    // The choice to open the group survives turning thinking back on and off
    // (the group keeps the key of its first call).
    await typeCommand(page, '/thoughts on')
    assert.deepEqual(await groupCounts(page), before)
    await typeCommand(page, '/thoughts off')
    assert.equal(await transcript.locator('[data-testid="tool-group"][data-count="3"]').first().getByTestId('tool-card').count(), 3)
    await page.setViewportSize({ width: 390, height: 844 })
    await shot(page, 'thoughts-merge-hidden-phone')
    await typeCommand(page, '/thoughts on')
    assert.deepEqual(errors, [])
  } finally {
    await context.close()
  }
})
