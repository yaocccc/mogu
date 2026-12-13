// Tool cards fold: every card starts folded; edit, write and worker open by
// themselves while they run and fold again about 3 s after; a choice of the
// user wins; folding never makes the transcript jump. Against the fake Pi:
//
//   bash scripts/e2e.sh e2e/tools.spec.mjs
//
// The fake Pi has a worker fixture (/mogu-worker, ~1.5 s) but no edit or
// write call and no codemode script, so those are covered by unit tests.
import { after, before, test } from 'node:test'
import assert from 'node:assert/strict'
import { env, launch, open, send, serve, shot, pairCredential } from './helpers.mjs'
import { secureSocket } from '../src/protocol/secure.mjs'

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

// A second client of the sandbox daemon, for driving the session directly.
class Wire {
  constructor() {
    this.next = 1
    this.pending = new Map()
  }
  async connect() {
    const url = new URL(env.url)
    const credential = await pairCredential('wire')
    this.ws = secureSocket(url.href, credential)
    await new Promise((resolve, reject) => {
      this.ws.onopen = resolve
      this.ws.onerror = reject
    })
    this.ws.onmessage = (e) => {
      const f = JSON.parse(e.data)
      if (f.id && this.pending.has(f.id)) {
        const p = this.pending.get(f.id)
        this.pending.delete(f.id)
        if (f.error) p.reject(new Error(f.error.code + ': ' + f.error.message))
        else p.resolve(f.result)
      }
    }
  }
  call(method, params) {
    const id = this.next++
    this.ws.send(JSON.stringify({ id, method, params }))
    return new Promise((resolve, reject) => this.pending.set(id, { resolve, reject }))
  }
  close() {
    this.ws?.close()
  }
}

async function until(fn, ms, what) {
  const end = Date.now() + ms
  for (;;) {
    if (await fn()) return
    if (Date.now() > end) throw new Error('timed out: ' + what)
    await new Promise((r) => setTimeout(r, 50))
  }
}

const gap = (page) => page.getByTestId('transcript').evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight)

/** A new session with one finished turn; returns its handle. */
async function session(page, wire) {
  const known = new Set((await wire.call('sessions.live', {})).sessions.map((s) => s.session))
  await page.getByTestId('home').waitFor()
  await send(page, 'hi')
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  let handle = ''
  for (let i = 0; i < 50 && !handle; i++) {
    handle = (await wire.call('sessions.live', {})).sessions.map((s) => s.session).find((s) => !known.has(s)) ?? ''
    if (!handle) await page.waitForTimeout(100)
  }
  assert.ok(handle, 'no new session')
  return handle
}

test('cards start folded; a running worker opens, then folds ~3 s after it ends, staying at the end', async () => {
  const { context, page, errors } = await open(browser, server.base)
  const shots = []
  await page.getByTestId('home').waitFor()
  await send(page, 'hi')
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  // History cards (the fixture's read and bash) are one-line headers.
  const transcript = page.getByTestId('transcript')
  const group = transcript.locator('[data-testid="tool-group"][data-count="2"]').first()
  await group.getByTestId('tool-group-toggle').click()
  for (const card of await group.getByTestId('tool-card').all()) assert.equal(await card.getAttribute('data-open'), 'false')
  await group.getByTestId('tool-group-toggle').click()

  await send(page, '/mogu-worker')
  const card = transcript.getByTestId('worker-card').last()
  await card.waitFor({ timeout: 15000 })
  await until(async () => (await card.getAttribute('data-status')) === 'running', 10000, 'worker running')
  assert.equal(await card.getAttribute('data-open'), 'true', 'a running worker opens by itself')
  // Open, each task is one line.
  const row = card.getByTestId('worker-task').first()
  const box = await row.boundingBox()
  assert.ok(box && box.height < 40, 'a task row is one line: ' + box?.height)
  shots.push(await shot(page, 'tools-worker-running'))

  await page.getByText('worker fixture done').first().waitFor({ timeout: 15000 })
  const ended = Date.now()
  assert.equal(await card.getAttribute('data-open'), 'true', 'still open right after it ends')
  await until(async () => (await card.getAttribute('data-open')) === 'false', 6000, 'folds after it ends')
  const after = Date.now() - ended
  assert.ok(after >= 2200 && after <= 4500, 'folded ' + after + ' ms after the end')
  // While following the end, folding keeps the transcript at the end.
  await page.waitForTimeout(200)
  assert.ok((await gap(page)) < 4, 'left the end after folding: ' + (await gap(page)))
  assert.equal(await page.getByTestId('latest').count(), 0)
  shots.push(await shot(page, 'tools-worker-folded'))

  // Unfolded by hand: short previews only.
  await card.getByTestId('worker-toggle').click()
  assert.equal(await card.getAttribute('data-open'), 'true')
  shots.push(await shot(page, 'tools-worker-open'))
  assert.deepEqual(errors, [])
  console.log('# screenshots', shots.join(' '))
  await context.close()
})

test('a card folded by hand while it runs stays folded', async () => {
  const { context, page, errors } = await open(browser, server.base, { width: 1440, height: 900 }, { colorScheme: 'dark' })
  await page.getByTestId('home').waitFor()
  await send(page, '/mogu-worker')
  const card = page.getByTestId('worker-card').last()
  await card.waitFor({ timeout: 15000 })
  await until(async () => (await card.getAttribute('data-open')) === 'true', 10000, 'opens while running')
  await card.getByTestId('worker-toggle').click()
  assert.equal(await card.getAttribute('data-open'), 'false')
  await page.getByText('worker fixture done').first().waitFor({ timeout: 15000 })
  await page.waitForTimeout(800)
  assert.equal(await card.getAttribute('data-open'), 'false')
  // Opened by hand after it ended: the timer cannot fold it.
  await card.getByTestId('worker-toggle').click()
  await page.waitForTimeout(3600)
  assert.equal(await card.getAttribute('data-open'), 'true')
  const dark = await shot(page, 'tools-worker-open-dark')
  assert.deepEqual(errors, [])
  console.log('# screenshots', dark)
  await context.close()
})

test('folding above the view does not move what is on screen', async () => {
  const wire = new Wire()
  await wire.connect()
  const { context, page, errors } = await open(browser, server.base, { width: 1440, height: 640 })
  try {
  const transcript = page.getByTestId('transcript')
  const handle = await session(page, wire)
  await send(page, '/mogu-worker')
  const card = transcript.getByTestId('worker-card').last()
  await page.getByText('worker fixture done').first().waitFor({ timeout: 15000 })
  // More messages below the card before it folds.
  for (let i = 1; i <= 5; i++) await wire.call('session.prompt', { session: handle, text: 'FILLER_' + i })
  await transcript.getByText('FILLER_5', { exact: true }).waitFor({ timeout: 5000 })
  assert.equal(await card.getAttribute('data-open'), 'true', 'the card folded before the check could start')
  // Scroll up by hand until the card is just above the view.
  await transcript.hover()
  await page.mouse.wheel(0, -120)
  // Let the wheel's own (smooth) scroll finish before placing the view.
  await page.waitForTimeout(500)
  await page.getByTestId('latest').waitFor()
  await transcript.evaluate((el) => {
    const c = el.querySelector('[data-testid="worker-card"]')
    const top = el.getBoundingClientRect().top
    el.scrollTop += c.getBoundingClientRect().bottom - top + 30
  })
  await page.waitForTimeout(150)
  const cardBottom = await card.evaluate((c) => c.getBoundingClientRect().bottom - c.closest('[data-testid="transcript"]').getBoundingClientRect().top)
  assert.ok(cardBottom < 0, 'the card is not above the view: ' + cardBottom)
  const anchor = transcript.locator('[data-role="user"]', { hasText: 'FILLER_2' })
  const before = (await anchor.boundingBox()).y
  assert.equal(await card.getAttribute('data-open'), 'true', 'the card folded before the check')
  await until(async () => (await card.getAttribute('data-open')) === 'false', 6000, 'folds')
  await page.waitForTimeout(250)
  const later = (await anchor.boundingBox()).y
  assert.ok(Math.abs(later - before) <= 2, 'the view jumped by ' + (later - before) + 'px')
  await page.getByTestId('latest').waitFor()
  const shotPath = await shot(page, 'tools-no-jump')
  assert.deepEqual(errors, [])
  console.log('# screenshots', shotPath)
  } finally {
    wire.close()
    await context.close()
  }
})

test('phone: folded cards and a short preview', async () => {
  for (const scheme of ['light', 'dark']) {
    const { context, page, errors } = await open(browser, server.base, { width: 390, height: 844 }, { colorScheme: scheme })
    await page.getByTestId('home').waitFor()
    await send(page, '/mogu-big')
    const big = page.locator('[data-testid="tool-card"][data-tool="bash"]', { hasText: 'fixture-big-output' }).last()
    await page.getByText('bash fixture done').first().waitFor({ timeout: 15000 })
    assert.equal(await big.getAttribute('data-open'), 'false')
    await big.getByTestId('tool-toggle').click()
    await big.getByTestId('tool-body').getByText('BIG_LINE_300').waitFor()
    const height = (await big.boundingBox()).height
    assert.ok(height < 260, 'the preview is short: ' + height)
    const s = await shot(page, 'tools-phone-' + scheme)
    assert.deepEqual(errors, [])
    console.log('# screenshots', s)
    await context.close()
  }
})
