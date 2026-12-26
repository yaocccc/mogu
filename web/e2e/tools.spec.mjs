// Tool cards fold: every card starts folded; edit, write and worker open by
// themselves while they run and fold again about 3 s after; a choice of the
// user wins; folding never makes the transcript jump. Against the fake Pi:
//
//   bash scripts/e2e.sh e2e/tools.spec.mjs
//
// The fake Pi has a worker fixture (/mogu-worker, ~1.5 s) but no edit or
// write call and no codemode script, so those are covered by unit tests.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { afterLayout, browserFixture, env, installPlugins, send, sendSettled, shot, poll, RoutedWire, newLiveSession } from './helpers.mjs'
import { routeRPC } from './rpc.mjs'

const site = browserFixture(() => installPlugins(['worker']))
const workerCard = '[data-testid="tool-card"][data-tool="worker"]'

function holdWorkerResult(t) {
  const gate = join(process.env.MOGU_TEST_DIR, 'hold-worker-result')
  writeFileSync(gate, '', { flag: 'wx' })
  const release = () => rmSync(gate, { force: true })
  t.after(release)
  return release
}

// A second client of the sandbox daemon, for driving the session directly.
const gap = (page) => page.getByTestId('transcript').evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight)

// A hovered one-line task row: its background, the gap from the card body
// edge to the row, and from the row edge to its first part and opener icon.
function rowHover(row) {
  return row.evaluate((el) => {
    const r = el.getBoundingClientRect()
    const body = el.closest('[data-testid="tool-body"]')?.getBoundingClientRect() ?? r
    const first = el.querySelector('[data-display-marker], [data-display-title]').getBoundingClientRect()
    const icon = el.querySelector('svg').getBoundingClientRect()
    const bg = getComputedStyle(el).backgroundColor
    return { filled: bg !== 'rgba(0, 0, 0, 0)' && bg !== 'transparent',
      outer: Math.min(r.left - body.left, body.right - r.right),
      inner: Math.min(first.left - r.left, r.right - icon.right) }
  })
}

// The layout of a one-line task row: overflow, height, the visible parts, the
// width the row gives the title (space) against its full text (natural), the
// visible dot separators, those with nothing visible on one side, and whether
// the meta, timer and dots are dim.
function rowLayout(row) {
  return row.evaluate((el) => {
    const shown = (n) => !!n && (n.nodeType === Node.TEXT_NODE ? !!n.textContent.trim() && shown(n.parentElement)
      : n.nodeType === Node.ELEMENT_NODE && n.getBoundingClientRect().width > 0 && !!n.textContent.trim())
    const shownTag = (n) => n?.nodeType === Node.ELEMENT_NODE && n.tagName.toLowerCase() === 'svg' && n.getBoundingClientRect().width > 0
    // The nearest visible neighbour of a node inside the row, either side.
    const side = (n, next) => {
      for (let at = n; at && at !== el; at = at.parentNode)
        for (let s = next ? at.nextSibling : at.previousSibling; s; s = next ? s.nextSibling : s.previousSibling)
          if (shown(s) || shownTag(s)) return true
      return false
    }
    const width = (q) => el.querySelector(q)?.getBoundingClientRect().width ?? 0
    const dots = [...el.querySelectorAll('[aria-hidden="true"]')].filter((d) => d.textContent.trim() === '·' && shown(d))
    const title = el.querySelector('[data-display-title]')
    const style = getComputedStyle(title)
    const timer = el.querySelector('.tabular-nums')
    const oneLine = [title, el.querySelector('[data-display-meta]'), timer]
      .every(n => n && n.offsetHeight <= Math.ceil(parseFloat(getComputedStyle(n).lineHeight)))
    const dim = [el.querySelector('[data-display-meta]'), timer, ...dots].every((n) => n?.classList.contains('text-dim'))
    return { over: el.scrollWidth - el.clientWidth, height: el.offsetHeight, oneLine, row: el.offsetWidth,
      title: title.offsetWidth, space: title.parentElement.offsetWidth, natural: title.scrollWidth,
      cut: style.textOverflow === 'ellipsis' && style.whiteSpace === 'nowrap',
      hint: width('[data-display-hint]'), meta: width('[data-display-meta]'),
      timer: timer && shown(timer) ? timer.textContent : '', dots: dots.length, dim,
      orphans: dots.filter((d) => !side(d, false) || !side(d, true)).length }
  })
}

// A row shows its status only as the marker icon and label, never as text.
async function markerOnly(row, label) {
  const marker = row.locator('[data-display-marker]')
  assert.ok(await marker.locator('svg').isVisible(), 'the marker icon for ' + label)
  assert.equal((await marker.innerText()).trim(), '', 'no duplicate text glyph for ' + label)
  assert.equal(await marker.getAttribute('aria-label'), label)
  assert.equal(await marker.getAttribute('title'), label)
  assert.ok(!/running|completed/.test(await row.innerText()), 'the row shows a status: ' + await row.innerText())
}

// The title must not move when the spinner turns into a check.
function markerLayout(row) {
  return row.evaluate((el) => {
    const marker = el.querySelector('[data-display-marker]')
    const icon = marker.querySelector('svg')
    const style = getComputedStyle(icon)
    return { themed: icon.classList.contains('text-accent'),
      turning: style.animationName !== 'none' && style.animationPlayState === 'running',
      width: marker.getBoundingClientRect().width,
      title: el.querySelector('[data-display-title]').getBoundingClientRect().left - el.getBoundingClientRect().left }
  })
}

async function runningWorker(t, page, transcript) {
  const release = holdWorkerResult(t)
  await send(page, '/mogu-worker')
  const card = transcript.locator(workerCard).last()
  await card.waitFor({ timeout: 15000 })
  await poll(async () => (await card.getAttribute('data-status')) === 'running', 10000, 'timed out: worker running')
  assert.equal(await card.getAttribute('data-open'), 'true', 'a running worker opens by itself')
  // Advance during the run so a timer started on open would fold too early.
  // The real worker finishes with the page clock paused.
  await page.clock.pauseAt(new Date(await page.evaluate(() => Date.now() + 1500)))
  assert.equal(await card.getAttribute('data-status'), 'running')
  return { card, release }
}

async function finishedWorker(page, card) {
  await page.getByText('worker fixture done').first().waitFor({ timeout: 15000 })
  assert.equal(await card.getAttribute('data-status'), 'done')
  assert.equal(await card.getAttribute('data-open'), 'true', 'still open right after it ends')
}

async function autoFold(page, card) {
  const expanded = (await card.boundingBox()).height
  await page.clock.runFor(2199)
  assert.equal(await card.getAttribute('data-open'), 'true', 'folded before 2200 ms')
  await page.clock.runFor(4500 - 2199)
  assert.equal(await card.getAttribute('data-open'), 'false', 'not folded by 4500 ms')
  await page.clock.resume()
  await afterLayout(page)
  assert.equal(await card.getByTestId('tool-body').count(), 0)
  assert.ok((await card.boundingBox()).height < expanded, 'folding shrinks the card')
}

test('cards start folded; a running worker opens, then folds ~3 s after it ends, staying at the end', async t => {
  const reads = []
  const { context, page, errors } = await site.open(undefined, { clock: true, onSocket(ws) {
    ws.on('framesent', ({ payload }) => {
      const { method } = JSON.parse(payload)
      if (['session.toolView', 'session.itemChunk'].includes(method)) reads.push(method)
    })
  } })
  t.after(() => context.close())
  const shots = []
  await page.getByTestId('empty-session').waitFor()
  await sendSettled(page, 'hi')
  // History cards (the fixture's read and bash) are one-line headers.
  const transcript = page.getByTestId('transcript')
  const group = transcript.locator('[data-testid="tool-group"][data-count="2"]').first()
  await group.getByTestId('tool-group-toggle').click()
  for (const card of await group.getByTestId('tool-card').all()) assert.equal(await card.getAttribute('data-open'), 'false')
  await group.getByTestId('tool-group-toggle').click()

  const { card, release } = await runningWorker(t, page, transcript)
  let running
  try {
    assert.equal(await card.locator('[data-display-source]').innerText(), 'worker')
    // The title counts the tasks by mode (both fixture tasks implement); no badge.
    assert.equal((await card.getByTestId('tool-summary').innerText()).trim(), '2 implement')
    // Each task is one clickable line: status marker, title, latest activity,
    // then preset, turns, latest context input ↑, cumulative output ↓, timer and opener.
    const row = card.locator('button[data-tool-view-key="0"]')
    assert.equal(await row.getAttribute('data-display-row'), 'line')
    assert.match(await row.innerText(), /Port worker cards/)
    await poll(async () => /normal · 2 turns? · ↑2K ↓1K/.test(await row.innerText())
      && (await row.locator('[data-display-hint]').count()) === 1, 10000, 'timed out: activity, turns and tokens on the running row')
    // Only a gap, no dot, between the title and the hint.
    assert.match(await row.locator('[data-display-hint]').innerText(), /^[^·]*cards\.go/)
    // The first task runs: its marker is the themed, turning spinner, no text.
    await markerOnly(row, 'running')
    running = await markerLayout(row)
    assert.ok(running.themed && running.turning && running.width >= 14, 'running marker: ' + JSON.stringify(running))
    assert.ok(!/650|<1K|ctx/.test(await row.innerText()), 'the running row shows raw, cumulative-input or old context tokens')
    assert.equal(await row.locator('[data-display-title]').getAttribute('title'), 'Port worker cards')
    const order = await row.evaluate((el) => [...el.querySelectorAll('[data-display-marker], [data-display-title], [data-display-hint], [data-display-meta]')]
      .map((n) => Object.keys(n.dataset)[0]))
    assert.deepEqual(order, ['displayMarker', 'displayTitle', 'displayHint', 'displayMeta'])
    const box = await row.boundingBox()
    assert.ok(box && box.height < 40, 'a task row is one line: ' + box?.height)
    shots.push(await shot(page, 'tools-worker-running'))
  } finally {
    release()
  }

  await finishedWorker(page, card)
  await autoFold(page, card)
  // While following the end, folding keeps the transcript at the end.
  assert.ok((await gap(page)) < 4, 'left the end after folding: ' + (await gap(page)))
  assert.equal(await page.getByTestId('latest').count(), 0)
  shots.push(await shot(page, 'tools-worker-folded'))

  // Unfolded by hand: one line per task, without full reports or activity details.
  await card.getByTestId('tool-toggle').click()
  assert.equal(await card.getAttribute('data-open'), 'true')
  assert.equal((await card.getByTestId('tool-summary').innerText()).trim(), '2 implement')
  // Header: title, a thin dot and the dim, compact timer, then the source.
  const head = await card.getByTestId('tool-summary').evaluate((el) => {
    const parts = [...el.parentElement.children].filter((n) => n.getBoundingClientRect().width > 0)
    const timer = el.parentElement.querySelector('.tabular-nums')
    return { text: parts.map((n) => n.textContent.trim()), dim: [parts[1], timer].every((n) => n?.classList.contains('text-dim')) }
  })
  assert.ok(head.dim && head.text.length === 4 && head.text[0] === '2 implement' && head.text[1] === '·'
    && /^\d+(m\d+)?s$/.test(head.text[2]) && head.text[3] === 'worker', 'card header: ' + JSON.stringify(head))
  const lines = card.locator('[data-display-row="line"]')
  assert.equal(await lines.count(), 2)
  for (const line of await lines.all()) {
    const h = (await line.boundingBox())?.height
    assert.ok(h && h < 40, 'a finished task row is one line: ' + h)
  }
  assert.match(await lines.nth(1).innerText(), /Verify inspector.*fast/s)
  // Finished rows keep the latest input (3000), not the cumulative input (30).
  assert.match(await lines.first().innerText(), /normal · 3 turns · ↑3K ↓1K/)
  assert.match(await lines.first().locator('[data-display-hint]').innerText(), /worker\.go/)
  assert.match(await lines.nth(1).innerText(), /fast · 1 turns? · ↑1K ↓<1K/)
  assert.equal(await lines.nth(1).locator('[data-display-hint]').count(), 0, 'a task without activity has no hint')
  for (const line of await lines.all()) {
    await markerOnly(line, 'completed')
    assert.equal((await markerLayout(line)).turning, false, 'a finished task marker still spins')
    const m = await rowLayout(line)
    assert.ok(m.over <= 1 && m.height < 40 && m.orphans === 0 && m.dots === 1 && m.dim && m.meta > 0 && /^\d+(m\d+)?s$/.test(m.timer),
      'wide task row: ' + JSON.stringify(m))
  }
  assert.ok((await rowLayout(lines.first())).hint > 20, 'the activity is visible on a wide row')
  // The activity sits one character after the title and a little further
  // from the stats.
  const gaps = await lines.first().evaluate((el) => {
    const box = (q) => el.querySelector(q).getBoundingClientRect()
    const probe = document.createElement('span')
    probe.textContent = '0'
    probe.style.cssText = 'position:absolute;visibility:hidden'
    el.querySelector('[data-display-hint]').append(probe)
    const ch = probe.getBoundingClientRect().width
    probe.remove()
    const title = box('[data-display-title]'), hint = box('[data-display-hint]'), meta = box('[data-display-meta]')
    return { ch, left: hint.left - title.right, right: meta.left - hint.right }
  })
  assert.ok(Math.abs(gaps.left - gaps.ch) <= 1.5, 'activity gap after the title: ' + JSON.stringify(gaps))
  assert.ok(gaps.right > gaps.left + 2, 'activity gap before the stats: ' + JSON.stringify(gaps))
  const finished = await markerLayout(lines.first())
  assert.ok(Math.abs(finished.title - running.title) <= 0.5 && Math.abs(finished.width - running.width) <= 0.5,
    'the title moved after the task finished: ' + JSON.stringify({ running, finished }))
  assert.equal(await card.locator('[data-display-marker] .animate-spin').count(), 0, 'a finished card still spins')
  const preview = await card.getByTestId('tool-body').textContent()
  for (const text of ['WORKER_TASK_ONE_DONE', 'WORKER_TASK_TWO_DONE', 'go test ./...'])
    assert.ok(!preview.includes(text), 'the card shows ' + text)
  // Hover fills the whole row without moving it, inset from the card edge
  // with room around the text and icon.
  const before = await lines.first().boundingBox()
  await lines.first().hover()
  await afterLayout(page)
  const hovered = await rowHover(lines.first())
  assert.deepEqual(await lines.first().boundingBox(), before, 'hover moves the row')
  assert.ok(hovered.filled && hovered.outer >= 4 && hovered.inner >= 4, 'hovered task row: ' + JSON.stringify(hovered))
  shots.push(await shot(page, 'tools-worker-open'))
  await page.mouse.move(0, 0)
  // On a phone the rows stay one line inside the card. The title gets a fair
  // share of the row and shows in full when it fits, else truncates.
  const wide = page.viewportSize()
  await page.setViewportSize({ width: 360, height: wide.height })
  await afterLayout(page)
  for (const line of await lines.all()) {
    const m = await rowLayout(line)
    // The entire compact tool row is the tap target.
    assert.ok(m.over <= 1 && m.height === 32 && m.oneLine && m.cut && m.space >= m.row * 0.35 && m.title <= m.space + 1
      && m.title + 1 >= Math.min(m.natural, m.space) && m.orphans === 0 && /\d/.test(m.timer),
      'phone task row: ' + JSON.stringify(m))
  }
  shots.push(await shot(page, 'tools-worker-open-phone'))
  await page.setViewportSize(wide)

  assert.deepEqual(reads, [], 'opening and folding the card must not load tasks or raw items')
  // The batch opens the generic tool details: raw output, arguments and
  // details as indented JSON, with no custom batch report.
  await card.getByTestId('tool-view').click()
  const detail = page.getByTestId('inspector').getByTestId('tool-detail')
  await detail.waitFor({ timeout: 10000 })
  assert.equal((await detail.getByTestId('tool-detail-output').innerText()).trim(), 'WORKER_BATCH_DONE')
  assert.equal(await detail.locator('[data-display-row], [data-display-raw], [data-tool-view-key]').count(), 0, 'a custom batch report')
  assert.doesNotMatch(await detail.innerText(), /^(Activity|Usage|活动|用量)$/m)
  await context.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: site.base })
  const copy = async (section, expected) => {
    await page.evaluate(() => navigator.clipboard.writeText('before copy'))
    await section.getByRole('button', { name: /^(Copy|复制)$/i }).click()
    await poll(async () => await page.evaluate(() => navigator.clipboard.readText()) === expected, 3000, 'raw tool copy mismatch')
  }
  await copy(detail.locator('section').filter({ has: page.getByTestId('tool-detail-output') }), 'WORKER_BATCH_DONE')
  const raw = {}
  for (const [key, name] of [['args', /^(Arguments|参数)$/i], ['details', /^(Details|详情)$/i]]) {
    const section = detail.locator('section').filter({ has: page.getByRole('button', { name }) })
    await section.getByRole('button', { name }).click()
    const text = await section.locator('pre').innerText()
    assert.match(text, /^\{\n  "/, key + ' is not indented JSON: ' + text.slice(0, 80))
    if (key === 'args') await copy(section, text)
    raw[key] = JSON.parse(text)
  }
  assert.deepEqual(raw.args.tasks.map((t) => t.title), ['Port worker cards', 'Verify inspector'])
  assert.equal(raw.details.kind, 'worker-ui')
  assert.deepEqual(raw.details.tasks.map((t) => t.result.summary[0]), ['WORKER_TASK_ONE_DONE', 'WORKER_TASK_TWO_DONE'])
  assert.equal(raw.details.tasks[1].result.validation[0].command, 'go test ./...')
  shots.push(await shot(page, 'tools-worker-detail'))
  assert.deepEqual(errors, [])
  console.log('# screenshots', shots.join(' '))
})

test('a narrow grouped Worker aligns its header and task with adjacent tools', async t => {
  const { context, page } = await site.open({ width: 474, height: 760 }, { locale: 'zh-CN' })
  t.after(() => context.close())
  await sendSettled(page, 'grouped tools')
  const timer = { startedAt: 1000, finishedAt: 25000 }
  await routeRPC(context, site.base, () => ({ response(f) {
    if (!f.result?.meta || !Array.isArray(f.result.items)) return
    f.result.itemBase = 0
    f.result.items = [
      { id: 'code', role: 'tool', toolName: 'codemode', hasResult: true },
      { id: 'batch', role: 'tool', toolName: 'worker', running: true, estimatedTokens: 194, display: {
        plugin: 'worker', expanded: true, title: [{ text: '1 review' }], timer,
        blocks: [{ kind: 'list', rows: [{
          spans: [{ text: '复审最终槽位顺序与旧草稿兼容性' }], marker: [{ text: '[loading]' }],
          hint: [{ text: 'read prefs.ts' }], meta: [{ text: 'deep · 9 turns · ↑7K ↓1K' }],
          timer, key: '0', action: { id: 'review-target', label: '打开任务' },
        }] }],
      } },
    ]
    return f
  } }))
  await page.reload()
  const card = page.locator(workerCard)
  const row = card.locator('button[data-display-row="line"][data-tool-view-key="0"]')
  await row.waitFor({ timeout: 10000 })
  const head = card.getByTestId('tool-head')
  const tool = page.locator('[data-tool="codemode"]').getByTestId('tool-head')
  const midY = async el => el.evaluate(e => { const r = e.getBoundingClientRect(); return r.y + r.height / 2 })
  const left = async el => (await el.boundingBox()).x
  assert.equal((await head.boundingBox()).height, (await tool.boundingBox()).height)
  assert.equal(await midY(head.getByTestId('tool-summary')), await midY(head.getByText('24s', { exact: true })))
  assert.equal(await left(head.getByTestId('tool-status')), await left(row.locator('[data-display-marker]')))
  assert.equal(await left(head.getByTestId('tool-toggle')), await left(row.locator('[data-display-title]')))
  assert.equal(await left(head.getByTestId('tool-view').locator('svg')), await left(row.locator(':scope > svg')))
  assert.equal((await rowLayout(row)).hint, 0)
})

test('a card folded by hand while it runs stays folded', async t => {
  const { context, page, errors } = await site.open({ width: 1440, height: 900 }, { colorScheme: 'dark', clock: true })
  t.after(() => context.close())
  await page.getByTestId('empty-session').waitFor()
  const release = holdWorkerResult(t)
  const card = page.getByTestId('transcript').locator(workerCard).last()
  try {
    await send(page, '/mogu-worker')
    await card.waitFor({ timeout: 15000 })
    await poll(async () => (await card.getAttribute('data-open')) === 'true', 10000, 'timed out: opens while running')
    await card.getByTestId('tool-toggle').click()
    assert.equal(await card.getAttribute('data-open'), 'false')
  } finally {
    release()
  }
  await page.getByText('worker fixture done').first().waitFor({ timeout: 15000 })
  await page.clock.runFor(800)
  assert.equal(await card.getAttribute('data-open'), 'false')
  // Opened by hand after it ended: the timer cannot fold it.
  await card.getByTestId('tool-toggle').click()
  assert.equal(await card.getAttribute('data-open'), 'true')
  await page.clock.fastForward(3600)
  assert.equal(await card.getAttribute('data-open'), 'true')
  const row = card.locator('[data-display-row="line"]').first()
  await row.hover()
  await poll(async () => {
    const hovered = await rowHover(row)
    return hovered.filled && hovered.outer >= 4 && hovered.inner >= 4
  }, 2000, 'timed out: hovered task row (dark)')
  const dark = await shot(page, 'tools-worker-open-dark')
  assert.deepEqual(errors, [])
  console.log('# screenshots', dark)
})

test('folding above the view does not move what is on screen', async (t) => {
  const wire = new RoutedWire()
  t.after(() => wire.close())
  await wire.connect()
  const { context, page, errors } = await site.open({ width: 1440, height: 640 }, { clock: true })
  t.after(() => context.close())
  const transcript = page.getByTestId('transcript')
  const handle = await newLiveSession(page, wire)
  await wire.bind(handle)
  const { card, release } = await runningWorker(t, page, transcript)
  release()
  await finishedWorker(page, card)
  // Keep the fold timer paused through all five submissions and positioning.
  for (let i = 1; i <= 5; i++) await wire.submit('FILLER_' + i)
  // Wait for FILLER_5's full turn (user + reply) to render so a late reply cannot
  // grow the transcript below FILLER_2 during the auto-fold measurement.
  // Use Node-side poll because page.clock is paused (browser rAF/timers are frozen).
  await poll(() => page.evaluate(() => {
    const rows = document.querySelectorAll('[data-testid="transcript"] :is([data-role="user"], [data-role="reply"])')
    const user = rows[rows.length - 2]
    const reply = rows[rows.length - 1]
    return user?.dataset.role === 'user' && user.innerText.split('\n')[0] === 'FILLER_5' &&
      reply?.dataset.role === 'reply' && reply.checkVisibility() && reply.innerText.trim() === 'Fixture prompt completed' &&
      !document.querySelector('[data-testid="stop"], [data-testid="working"][data-state="spin"]')
  }), 10000, 'timed out: FILLER_5 reply')
  assert.equal(await card.getAttribute('data-open'), 'true', 'the card folded before the check could start')
  // Scroll up by hand until the card is just above the view.
  await transcript.hover()
  const initialGap = await gap(page)
  await page.mouse.wheel(0, -120)
  await page.getByTestId('latest').waitFor()
  // Latest appears on wheel input, before Chromium completes the scroll.
  await poll(async () => await gap(page) >= initialGap + 118, 5000, 'wheel did not finish scrolling')
  await card.evaluate((c) => {
    const el = c.closest('[data-testid="transcript"]')
    const top = el.getBoundingClientRect().top
    // The native scroll event records the reading anchor even with the page clock paused.
    return new Promise((resolve, reject) => {
      const signal = AbortSignal.timeout(5000)
      signal.onabort = () => reject(signal.reason)
      el.addEventListener('scroll', () => resolve(), { once: true, signal })
      el.scrollTop += c.getBoundingClientRect().bottom - top + 30
    })
  })
  const cardBottom = await card.evaluate((c) => c.getBoundingClientRect().bottom - c.closest('[data-testid="transcript"]').getBoundingClientRect().top)
  assert.ok(cardBottom < 0, 'the card is not above the view: ' + cardBottom)
  const anchor = transcript.locator('[data-role="user"]', { hasText: 'FILLER_2' })
  const before = (await anchor.boundingBox()).y
  const gapBefore = await gap(page)
  assert.equal(await card.getAttribute('data-open'), 'true', 'the card folded before the check')
  await autoFold(page, card)
  const later = (await anchor.boundingBox()).y
  const jump = later - before
  const gapAfter = await gap(page)
  const shotPath = await shot(page, Math.abs(jump) <= 2 ? 'tools-no-jump' : 'tools-jump')
  assert.ok(Math.abs(jump) <= 2, `the view jumped by ${jump}px (gap ${gapBefore} → ${gapAfter}px); ${shotPath}`)
  assert.ok(gapBefore > 0 && Math.abs(gapAfter - gapBefore) <= 2, `scroll gap ${gapBefore} → ${gapAfter}px`)
  await page.getByTestId('latest').waitFor()
  assert.deepEqual(errors, [])
  console.log('# screenshots', shotPath)
})

test('phone: folded cards and a short preview', async () => {
  for (const scheme of env.shots ? ['light', 'dark'] : ['light']) {
    const { context, page, errors } = await site.open({ width: 390, height: 844 }, { colorScheme: scheme })
    await page.getByTestId('empty-session').waitFor()
    await send(page, '/mogu-big')
    const big = page.locator('[data-testid="tool-card"][data-tool="bash"]', { hasText: 'fixture-big-output' }).last()
    await page.getByText('bash fixture done').first().waitFor({ timeout: 15000 })
    assert.equal(await big.getAttribute('data-open'), 'false')
    // The drawn radius (CSS clips one larger than half the height) stays the
    // folded card's half height when it unfolds and folds again.
    const corner = () => big.evaluate(el => Math.min(parseFloat(getComputedStyle(el).borderRadius), el.offsetHeight / 2))
    const folded = await big.evaluate(el => el.offsetHeight / 2)
    assert.equal(await corner(), folded)
    // The editor is still focused after sending, so this press also blurs it:
    // the composer must not collapse under the press and move the card.
    assert.equal(await page.getByTestId('composer-input').evaluate(el => el === document.activeElement), true)
    await big.getByTestId('tool-toggle').click()
    assert.equal(await big.getAttribute('data-open'), 'true', 'one tap opens the card')
    await big.getByTestId('tool-body').getByText('BIG_LINE_300').waitFor()
    assert.equal(await corner(), folded, 'an unfolded card keeps its corners')
    const height = (await big.boundingBox()).height
    assert.ok(height < 260, 'the preview is short: ' + height)
    const s = await shot(page, 'tools-phone-' + scheme)
    await big.getByTestId('tool-toggle').click()
    await big.getByTestId('tool-body').waitFor({ state: 'detached' })
    assert.equal(await corner(), folded, 'folding again keeps the corners')
    assert.deepEqual(errors, [])
    console.log('# screenshots', s)
    await context.close()
  }
})
