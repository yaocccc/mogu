// Showing and hiding the model's thinking (the Appearance setting). With thinking hidden, tool calls of several assistant messages
// that only thinking separated form one group. The fake Pi has no run with
// several thinking messages, so the second part adds one to the snapshots
// the page receives (a decrypted RPC fixture in the browser); nothing is changed
// in the daemon or its files. Run with: bash scripts/e2e.sh e2e/thoughts.spec.mjs
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { browserFixture, closeSettings, pickThinking, send, sendSettled, shot, poll } from './helpers.mjs'

const site = browserFixture()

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

const thinkingCount = (page) => page.getByTestId('transcript').locator('[data-role="thinking"]').count()
const groupCounts = (page) =>
  page.getByTestId('transcript').locator('[data-testid="tool-group"]').evaluateAll((els) => els.map((e) => e.dataset.count))

/** No single-line label in the transcript wraps: each fits one line box. */
async function wrappedLabels(page) {
  return page.evaluate(() => {
    const selectors = {
      thinking: '[data-testid="thinking-toggle"] > span',
      group: '[data-testid="tool-group-toggle"] > span',
      tool: '[data-testid="tool-toggle"] > span',
      working: '[data-testid="working"] span',
      // No failure or queued send is required for this run.
      failed: '[data-testid="tool-failed"]',
      queued: '[data-testid="queued-label"]',
    }
    const checked = {}
    const bad = []
    for (const [kind, selector] of Object.entries(selectors)) {
      checked[kind] = 0
      for (const el of document.querySelectorAll(selector)) {
        const r = el.getBoundingClientRect()
        if (!r.height || !el.textContent.trim()) continue
        checked[kind]++
        const line = parseFloat(getComputedStyle(el).lineHeight) || parseFloat(getComputedStyle(el).fontSize) * 1.5
        if (r.height > line * 1.6) bad.push(el.textContent.trim().slice(0, 30) + ' ' + Math.round(r.height))
      }
    }
    return { checked, bad }
  })
}

async function assertSingleLine(page, required) {
  const { checked, bad } = await wrappedLabels(page)
  for (const kind of required) assert.ok(checked[kind] > 0, 'no visible ' + kind + ' label measured')
  assert.deepEqual(bad, [])
}

test('the setting hides thinking, persist, and keep labels on one line', async () => {
  const { context, page, errors } = await site.open()
  try {
    await sendSettled(page, 'hi')
    const transcript = page.getByTestId('transcript')
    // Shown by default: the history has THINKING_VISIBLE_MARKER.
    assert.ok((await thinkingCount(page)) >= 1)
    await transcript.getByTestId('thinking-toggle').first().click()
    await transcript.getByText('THINKING_VISIBLE_MARKER').waitFor()
    await shot(page, 'thoughts-shown-desktop')

    await pickThinking(page, false)
    await poll(async () => (await thinkingCount(page)) === 0, 4000, 'timed out waiting for the setting to hide thinking')
    assert.equal(await transcript.getByText('THINKING_VISIBLE_MARKER').count(), 0)
    await shot(page, 'thoughts-hidden-desktop')

    // A reload keeps it.
    await page.reload()
    await page.getByTestId('composer-input').waitFor({ timeout: 15000 })
    await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
    assert.equal(await thinkingCount(page), 0)

    // The setting shows the same state; a click saves at once and closing keeps it.
    await page.getByTestId('open-settings').click()
    const row = page.getByTestId('setting-thinking')
    await row.waitFor()
    assert.equal(await row.getByRole('radio', { name: 'Hide' }).getAttribute('aria-checked'), 'true')
    await row.getByRole('radio', { name: 'Show' }).click()
    await poll(async () => (await thinkingCount(page)) >= 1, 4000, 'timed out waiting for the setting to show thinking')
    assert.equal(await page.evaluate(() => localStorage.getItem('mogu.web.v1:pref:showThinking')), 'true')
    await closeSettings(page)
    assert.ok((await thinkingCount(page)) >= 1, 'closing the settings kept thinking shown')

    // Narrow: the labels stay on one line, with the details pane open too.
    await page.setViewportSize({ width: 390, height: 844 })
    await send(page, '/mogu-slow')
    await transcript.locator('[data-role="thinking"]').first().waitFor()
    // On the phone the group is folded and the working line is replaced by metrics.
    await assertSingleLine(page, ['thinking', 'group'])
    await shot(page, 'thoughts-shown-phone')
    await page.setViewportSize({ width: 1100, height: 900 })
    const group = transcript.getByTestId('tool-group').first()
    await group.getByTestId('tool-group-toggle').click()
    const view = group.getByTestId('tool-view').first()
    await view.waitFor({ state: 'visible' })
    await view.click()
    await page.getByTestId('inspector').waitFor({ state: 'visible', timeout: 5000 })
    await assertSingleLine(page, ['thinking', 'group', 'tool', 'working'])
    assert.deepEqual(errors, [])
  } finally {
    await context.close()
  }
})

test('hidden thinking joins the tool calls it separated into one group', async () => {
  // Once armed (after the run has ended), add EXTRA at the end of the
  // snapshot the page gets when it subscribes again: an idle session gets
  // no patches that could disagree with it.
  let armed = false
  const { context, page, errors } = await site.open({ width: 1440, height: 900 }, { routeRPC: () => ({
    response(f) {
      const snap = f.result
      if (armed && Array.isArray(snap?.items) && 'revision' in snap && !snap.meta?.busy && snap.items.some(i => i.role === 'user')) {
        snap.items.push(...EXTRA)
        return f
      }
    },
  }) })
  try {
    await sendSettled(page, 'hi merge')
    await page.waitForTimeout(500)
    armed = true
    await page.reload()
    await page.getByText('MERGE_REPLY_END').first().waitFor({ timeout: 15000 })
    const transcript = page.getByTestId('transcript')
    const before = await groupCounts(page)
    assert.ok(before.includes('1') && before.includes('2'), 'shown: grouped by message ' + before)
    assert.ok((await thinkingCount(page)) >= 3)
    await transcript.getByText('MERGE_REPLY_END').scrollIntoViewIfNeeded()
    await shot(page, 'thoughts-merge-shown')

    await pickThinking(page, false)
    await poll(async () => (await groupCounts(page)).includes('3'), 4000, 'timed out waiting for the merged group')
    const after = await groupCounts(page)
    assert.ok(after.includes('3'), 'hidden: one group of 3 calls ' + after)
    // Merging must not leave duplicate calls in the transcript.
    const calls = (groups) => groups.reduce((sum, count) => sum + Number(count), 0)
    assert.equal(calls(after), calls(before))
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
    await pickThinking(page, true)
    await poll(async () => (await thinkingCount(page)) >= 3, 4000, 'timed out waiting for thinking shown again')
    assert.deepEqual(await groupCounts(page), before)
    await pickThinking(page, false)
    await poll(async () => (await thinkingCount(page)) === 0, 4000, 'timed out waiting for thinking hidden again')
    assert.equal(await transcript.locator('[data-testid="tool-group"][data-count="3"]').first().getByTestId('tool-card').count(), 3)
    await page.setViewportSize({ width: 390, height: 844 })
    await shot(page, 'thoughts-merge-hidden-phone')
    await pickThinking(page, true)
    assert.deepEqual(errors, [])
  } finally {
    await context.close()
  }
})
