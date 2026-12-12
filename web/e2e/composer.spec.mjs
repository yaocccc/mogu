// The input box against the fake Pi: completion, model panel, steering and
// stopping a run, attachments, phone layout and dark theme, the controls in
// the box and the state under it (context ring, Git, hints) at every
// conversation width, read-only, and queued messages (shown in the
// conversation only) with Take back.
import { after, before, test } from 'node:test'
import assert from 'node:assert/strict'
import { mkdir, readFile, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { env, launch, open, pairPage, send, serve, shot } from './helpers.mjs'

let server
let browser

// A file in the sandbox project for "@" completion (never the repository).
const proj = process.env.MOGU_E2E ? join(process.env.MOGU_E2E, 'proj') : ''

before(async () => {
  if (proj) {
    await mkdir(join(proj, 'src'), { recursive: true })
    await writeFile(join(proj, 'src', 'hello.ts'), 'export const hello = 1\n')
  }
  server = await serve()
  browser = await launch()
})

after(async () => {
  await browser?.close()
  await server?.close()
})

const options = (page) => page.locator('[data-testid="completion"] [role="option"]')
const footer = (page) => page.getByTestId('model-button')
/** modelIs waits for the model control (and, if given, the thinking control) to show these values. */
async function modelIs(page, model, thinking) {
  await page.waitForFunction(
    ([m, l]) =>
      document.querySelector('[data-testid="model-name"]')?.textContent?.trim() === m &&
      (!l || document.querySelector('[data-testid="thinking-button"]')?.textContent?.trim() === l),
    [model, thinking],
    { timeout: 10000 },
  )
}

test('completion, model panel, steering and stopping', async () => {
  const { context, page, errors } = await open(browser, server.base)
  const input = page.getByTestId('composer-input')
  await send(page, 'hi')
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  await page.getByTestId('footer-ctx').waitFor({ timeout: 10000 })
  await modelIs(page, 'fixture-model', 'medium')

  // "/" lists client commands (and Pi's, none here).
  await input.fill('/')
  await page.getByTestId('completion').waitFor()
  const labels = await options(page).evaluateAll((els) => els.map((e) => e.getAttribute('data-label')))
  for (const want of ['/new', '/model', '/thinking', '/compact', '/abort']) assert.ok(labels.includes(want), want + ' missing in ' + labels)
  assert.ok(!labels.includes('/close'), 'there is nothing to close')
  await input.fill('/comp')
  const slash = await shot(page, 'composer-slash')
  await input.press('Enter')
  assert.equal(await input.inputValue(), '/compact ')

  // "@" asks the daemon for files of the session's directory.
  await input.fill('')
  await input.pressSequentially('see @src/he')
  await page.locator('[data-label="src/hello.ts"]').waitFor({ timeout: 5000 })
  const files = await shot(page, 'composer-files')
  await input.press('Enter')
  assert.equal(await input.inputValue(), 'see @src/hello.ts ')
  // Moving the caret across "@" never breaks anything.
  for (let i = 0; i < 20; i++) await input.press('ArrowLeft')
  for (let i = 0; i < 20; i++) await input.press('ArrowRight')
  await input.fill('')

  // Selecting in the routed picker stages a model/effort; it is not a native send.
  const nativeSettings = async () => (await readFile(join(process.env.MOGU_E2E, 'wire.jsonl'), 'utf8'))
    .trimEnd().split('\n').map(line => JSON.parse(line)).filter(r => r.kind === 'settings_at_prompt')
  const initial = await nativeSettings()
  await input.fill('/model')
  await input.press('Enter')
  await page.getByTestId('model-panel').waitFor()
  await page.locator('[data-model="fixture-second"]').waitFor({ timeout: 5000 })
  assert.equal(await page.getByTestId('backend-filters').count(), 0, 'single backend needs no filter')
  assert.equal(await page.locator('[role="option"][aria-selected="true"]').getAttribute('data-model'), 'fixture-model')
  await page.locator('[data-level="high"]').click()
  await page.waitForFunction(() => document.querySelector('[data-testid="thinking-button"]')?.textContent?.trim() === 'high', null, { timeout: 10000 })
  await page.waitForFunction(() => document.querySelector('[data-level="high"]')?.getAttribute('aria-pressed') === 'true', null, { timeout: 5000 })
  await page.waitForTimeout(250) // let the color transition finish
  const panel = await shot(page, 'composer-model-panel')
  await page.locator('[data-model="fixture-second"]').click()
  await page.getByTestId('model-panel').waitFor({ state: 'hidden' })
  await modelIs(page, 'fixture-second', 'high')
  assert.deepEqual(await nativeSettings(), initial, 'selection executed a prompt')
  await send(page, 'check the staged model and effort')
  await page.getByText('Fixture prompt completed', { exact: true }).nth(1).waitFor({ timeout: 10000 })
  const settings = (await nativeSettings()).slice(initial.length)
  assert.equal(settings.length, 1)
  assert.equal(settings[0].model, 'fixture-second')
  assert.equal(settings[0].thinking, 'high')

  // Keyboard: Enter applies the highlighted model and closes the panel.
  await footer(page).click()
  await page.getByTestId('model-panel').waitFor()
  await page.locator('[data-model="fixture-model"]').waitFor({ timeout: 5000 })
  await page.keyboard.press('ArrowUp')
  await page.keyboard.press('Enter')
  await page.getByTestId('model-panel').waitFor({ state: 'hidden' })
  await modelIs(page, 'fixture-model', 'high')

  // A slow run: Enter steers it, Esc stops it.
  await send(page, '/mogu-slow')
  await page.getByTestId('stop').waitFor({ timeout: 10000 })
  await page.getByText('slow2').first().waitFor({ timeout: 10000 })
  await input.fill('steer me')
  await input.press('Enter')
  await page.waitForFunction(() => document.querySelector('[data-testid="composer-input"]')?.value === '', null, { timeout: 5000 })
  assert.equal(await page.getByTestId('behavior').count(), 0, 'no steer/follow-up switch')
  // The input box has exactly the width of the message column.
  const edges = await page.evaluate(() => ['transcript-column', 'composer-column'].map((id) => {
    const r = document.querySelector(`[data-testid="${id}"]`).getBoundingClientRect()
    return [r.left, r.right]
  }))
  assert.ok(Math.abs(edges[0][0] - edges[1][0]) <= 1 && Math.abs(edges[0][1] - edges[1][1]) <= 1, 'columns differ: ' + JSON.stringify(edges))
  const working = await shot(page, 'composer-working')
  await input.press('Escape')
  await page.getByTestId('stop').waitFor({ state: 'hidden', timeout: 10000 })
  await page.waitForTimeout(400)
  assert.equal(await page.getByText('SLOW_DONE').count(), 0, 'the run was not stopped')

  // Images: attach a PNG through the file picker, then remove it.
  const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==', 'base64')
  await page.getByTestId('file-input').setInputFiles({ name: 'dot.png', mimeType: 'image/png', buffer: png })
  await page.locator('[data-testid="attachments"] img').waitFor()
  await page.getByTestId('file-input').setInputFiles({ name: 'evil.png', mimeType: 'image/png', buffer: Buffer.from('<svg onload=alert(1)>') })
  await page.waitForTimeout(200)
  assert.equal(await page.locator('[data-testid="attachments"] img').count(), 1, 'a non-image was attached')
  const attached = await shot(page, 'composer-attachment')
  await page.getByTestId('remove-image').click()
  assert.equal(await page.locator('[data-testid="attachments"] img').count(), 0)

  assert.deepEqual(errors, [])
  console.log('screenshots', slash, files, panel, working, attached)
  await context.close()
})

test('phone layout and dark theme', async () => {
  const phone = await open(browser, server.base, { width: 390, height: 844 })
  const input = phone.page.getByTestId('composer-input')
  await input.click()
  await input.type('first line')
  await input.press('Shift+Enter')
  await input.type('second line')
  assert.equal(await input.inputValue(), 'first line\nsecond line')
  await footer(phone.page).click()
  await phone.page.getByTestId('model-panel').waitFor()
  await phone.page.waitForTimeout(400)
  const mobile = await shot(phone.page, 'composer-mobile-panel')
  const box = await phone.page.getByTestId('model-panel').boundingBox()
  assert.ok(box && box.x >= 0 && box.x + box.width <= 390, 'panel leaves the screen: ' + JSON.stringify(box))
  await phone.page.keyboard.press('Escape')
  await phone.page.getByTestId('model-panel').waitFor({ state: 'hidden' })
  const mobileInput = await shot(phone.page, 'composer-mobile')
  assert.deepEqual(phone.errors, [])
  await phone.context.close()

  const dark = await open(browser, server.base, { width: 1440, height: 900 }, { colorScheme: 'dark' })
  await send(dark.page, 'hello dark')
  await dark.page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  await footer(dark.page).click()
  await dark.page.getByTestId('model-panel').waitFor()
  await dark.page.locator('[data-model="fixture-second"]').waitFor({ timeout: 5000 })
  const darkShot = await shot(dark.page, 'composer-dark-panel')
  assert.deepEqual(dark.errors, [])
  console.log('screenshots', mobile, mobileInput, darkShot)
  await dark.context.close()
})

/** layout measures the input box, the lines above and under it, and the message column. */
async function layout(page) {
  return page.evaluate(() => {
    const box = (sel) => {
      const el = document.querySelector(sel)
      if (!el) return null
      const r = el.getBoundingClientRect()
      return { left: r.left, right: r.right, top: r.top, bottom: r.bottom }
    }
    return {
      messages: box('[data-testid="transcript-column"]'),
      column: box('[data-testid="composer-column"]'),
      box: box('[data-testid="composer-box"]'),
      status: box('[data-testid="composer-status"]'),
      working: box('[data-testid="working"]'),
      overflow: document.documentElement.scrollWidth - document.documentElement.clientWidth,
    }
  })
}
const near = (a, b) => Math.abs(a - b) <= 1

test('controls in the box, the environment under it, metrics above it, at every width', async () => {
  const { context, page, errors } = await open(browser, server.base)
  await send(page, 'hi status')
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  await page.getByTestId('footer-ctx').waitFor({ timeout: 10000 })
  await page.locator('[data-testid="working"][data-state="done"]').waitFor({ timeout: 10000 })
  const box = page.getByTestId('composer-box')
  const status = page.getByTestId('composer-status')
  // Inside the box only things you act on; the environment is under it.
  for (const id of ['attach', 'model-button', 'thinking-button', 'send']) assert.equal(await box.getByTestId(id).count(), 1, id + ' not in the box')
  for (const id of ['footer-ctx', 'footer-hint']) {
    assert.equal(await box.getByTestId(id).count(), 0, id + ' in the box')
    assert.equal(await status.getByTestId(id).count(), 1, id + ' not under the box')
  }
  assert.equal(await status.locator('button').count(), 0, 'a control in the status line')
  // Context usage: an icon and the numbers, no progress ring.
  assert.equal(await page.getByTestId('footer-ctx').locator('svg').count(), 1, 'one context icon')
  assert.equal(await page.getByTestId('footer-ctx').locator('svg circle').count(), 0, 'no progress ring')
  assert.equal(await page.getByTestId('footer-ctx').getAttribute('data-level'), 'ok')
  assert.match(await page.getByTestId('footer-hint').innerText(), /Enter/)
  // The working line and the status line share one look.
  const looks = await page.evaluate(() =>
    ['working', 'composer-status'].map((id) => {
      const s = getComputedStyle(document.querySelector(`[data-testid="${id}"]`))
      return s.fontSize
    }),
  )
  assert.equal(looks[0], looks[1], 'working line and status line sizes differ: ' + looks)
  // Hovering the ring explains it.
  await page.getByTestId('footer-ctx').hover()
  await page.getByRole('tooltip').waitFor({ timeout: 3000 })
  assert.match(await page.getByRole('tooltip').innerText(), /200,000/)
  const shots = [await shot(page, 'composer-idle-light')]

  for (const width of ['760', '1200', '900']) {
    await send(page, '/width ' + width)
    await page.waitForTimeout(250)
    const l = await layout(page)
    for (const k of ['column', 'box', 'status', 'working']) {
      assert.ok(near(l[k].left, l.messages.left) && near(l[k].right, l.messages.right), `${width}: ${k} is not aligned: ` + JSON.stringify(l))
    }
    assert.ok(l.status.top >= l.box.bottom - 1, width + ': the status line is not under the box')
    assert.ok(l.working.bottom <= l.box.top + 1, width + ': the working line is not above the box')
    assert.ok(l.overflow <= 0, width + ': sideways scroll')
    if (width !== '900') shots.push(await shot(page, 'composer-width-' + width))
  }
  assert.deepEqual(errors, [])
  await context.close()

  // Dark idle, and a phone: hints give way, nothing overflows.
  const dark = await open(browser, server.base, { width: 1440, height: 900 }, { colorScheme: 'dark' })
  await send(dark.page, 'hi dark')
  await dark.page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  await dark.page.getByTestId('footer-ctx').waitFor({ timeout: 10000 })
  shots.push(await shot(dark.page, 'composer-idle-dark'))
  assert.deepEqual(dark.errors, [])
  await dark.context.close()

  const phone = await open(browser, server.base, { width: 390, height: 844 })
  await send(phone.page, 'hi phone')
  await phone.page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  await phone.page.getByTestId('footer-ctx').waitFor({ timeout: 10000 })
  const p = await layout(phone.page)
  assert.ok(p.overflow <= 0 && p.status.right <= 390, 'phone: the status line overflows ' + JSON.stringify(p))
  assert.equal(await phone.page.getByTestId('footer-hint').isVisible(), false, 'phone: key hints shown')
  shots.push(await shot(phone.page, 'composer-idle-phone'))
  assert.deepEqual(phone.errors, [])
  await phone.context.close()
  console.log('screenshots', ...shots)
})

test('a routed draft shows the selected thinking and Fastmode multipliers', async () => {
  const context = await browser.newContext({ viewport: { width: 960, height: 720 }, colorScheme: 'light' })
  try {
    // The normal fixture has no openai-codex catalog entry. Supply only the
    // two discovery replies; no selection, setting or prompt is sent upstream.
    await context.routeWebSocket(/\/ws/, ws => {
      const upstream = ws.connectToServer()
      ws.onMessage(m => {
        const f = JSON.parse(String(m))
        if (f.method === 'fast.get') ws.send(JSON.stringify({ id: f.id, result: { level: 'fast', levels: ['normal', 'fast', 'ultrafast'] } }))
        else if (f.method === 'models.preview') ws.send(JSON.stringify({ id: f.id, result: { thinking: 'medium', defaultRoute: 'cx:m', routes: [{ routeId: 'cx:m', backendId: 'cx', backendName: 'Codex', model: 'fixture-model', name: 'Fixture model', provider: 'openai-codex', available: true, thinking: ['low', 'medium', 'high'] }] } }))
        else upstream.send(m)
      })
      upstream.onMessage(m => ws.send(m))
    })
    const page = await context.newPage()
    await pairPage(page, server.base)
    await page.getByTestId('model-fast').filter({ hasText: 'x2.5' }).waitFor()
    await footer(page).click()
    const fast = page.getByTestId('fastmode').locator('[aria-pressed="true"]')
    assert.equal((await fast.textContent()).trim(), 'fast x2.5')
    // A fresh routed draft prefers high even when the preview reports medium.
    const selected = page.getByTestId('thinking-levels').locator('[aria-pressed="true"]')
    assert.equal(await selected.getAttribute('data-level'), 'high')
    await page.locator('[data-level="medium"]').click()
    assert.equal(await selected.getAttribute('data-level'), 'medium')
    assert.equal((await fast.textContent()).trim(), 'fast x2.5')
    assert.equal(await page.getByTestId('backend-filters').count(), 0)
    await shot(page, 'route-single-fast')
  } finally { await context.close() }
})

test('a read-only session: controls are off, the reason is shown', async () => {
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1, locale: 'en-US' })
  // The fake Pi never runs under another writer: mark every snapshot read-only.
  await context.routeWebSocket(/\/ws/, (ws) => {
    const upstream = ws.connectToServer()
    ws.onMessage((m) => upstream.send(m))
    upstream.onMessage((m) => {
      try {
        const f = JSON.parse(String(m))
        let meta = null
        if (f.result && typeof f.result === 'object' && f.result.meta && 'revision' in f.result) meta = f.result.meta
        if (f.event === 'session.patch' && f.data?.meta) meta = f.data.meta
        if (meta && meta.file) {
          Object.assign(meta, { readOnly: true, owner: 'pi (pid 4242)' })
          return ws.send(JSON.stringify(f))
        }
      } catch {}
      ws.send(m)
    })
  })
  const page = await context.newPage()
  const errors = []
  page.on('pageerror', (e) => errors.push(String(e)))
  await pairPage(page, server.base)
  await page.getByTestId('composer-input').waitFor({ timeout: 15000 })
  await send(page, 'hi readonly')
  await page.waitForFunction(() => document.querySelector('[data-testid="composer-input"]')?.disabled, null, { timeout: 15000 })
  assert.match(await page.getByTestId('composer-input').getAttribute('placeholder'), /Read-only/)
  assert.equal(await page.getByTestId('model-button').isDisabled(), true)
  assert.equal(await page.getByTestId('attach').isDisabled(), true)
  assert.equal(await page.getByTestId('footer-hint').count(), 0, 'hints for a box you cannot type in')
  const s = await shot(page, 'composer-readonly')
  assert.deepEqual(errors, [])
  console.log('screenshots', s)
  await context.close()
})

/**
 * queuePage opens a page whose daemon traffic gets a fixed queue: the fake Pi
 * never reports queue_update, so steering and follow-up lists are added to
 * every snapshot and patch meta, and session.dequeue answers with them.
 */
const QUEUE = { steering: ['turn left at the next step'], followUp: ['then summarise what changed'] }
async function queuePage(viewport, colorScheme) {
  const context = await browser.newContext({ viewport, deviceScaleFactor: 1, colorScheme, locale: 'en-US' })
  const errors = []
  await context.routeWebSocket(/\/ws/, (ws) => {
    const upstream = ws.connectToServer()
    const dequeues = new Set()
    ws.onMessage((m) => {
      try {
        const f = JSON.parse(String(m))
        if (f.method === 'session.dequeue') dequeues.add(f.id)
      } catch {}
      upstream.send(m)
    })
    upstream.onMessage((m) => {
      try {
        const f = JSON.parse(String(m))
        if (dequeues.has(f.id)) return ws.send(JSON.stringify({ id: f.id, result: QUEUE }))
        let meta = null
        if (f.result && typeof f.result === 'object' && f.result.meta && 'revision' in f.result) meta = f.result.meta
        if (f.event === 'session.patch' && f.data?.meta) meta = f.data.meta
        if (meta) {
          Object.assign(meta, QUEUE)
          return ws.send(JSON.stringify(f))
        }
      } catch {}
      ws.send(m)
    })
  })
  const page = await context.newPage()
  page.on('pageerror', (e) => errors.push(String(e)))
  page.on('console', (m) => {
    if (m.type() === 'error') errors.push(m.text())
    if (env.token && m.text().includes(env.token)) errors.push('token in the console')
  })
  await pairPage(page, server.base)
  await page.getByTestId('composer-input').waitFor({ timeout: 15000 })
  await send(page, 'hi queue')
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  await page.getByTestId('queued-message').first().waitFor({ timeout: 10000 })
  return { context, page, errors }
}

test('queued messages: in the conversation only, one style, Take back and Alt+Up', async () => {
  const { context, page, errors } = await queuePage({ width: 1440, height: 900 }, 'light')
  const input = page.getByTestId('composer-input')
  // Nothing above the input; the conversation shows both kinds alike.
  assert.equal(await page.getByTestId('queue').count(), 0, 'queue list above the input')
  assert.deepEqual(await page.getByTestId('queued-message').allInnerTexts(), [...QUEUE.steering, ...QUEUE.followUp])
  const block = page.getByTestId('queued')
  assert.doesNotMatch(await block.innerText(), /steer|follow-up/i)
  assert.equal(await page.getByTestId('queued-label').innerText(), 'Queued · 2')
  const dashed = await page.getByTestId('queued-message').first().evaluate((el) => getComputedStyle(el).borderStyle)
  assert.notEqual(dashed, 'dashed')
  // Aligned with your own bubbles on the right.
  const user = await page.locator('[data-role="user"] > div').last().boundingBox()
  const q = await page.getByTestId('queued-message').first().boundingBox()
  assert.ok(Math.abs(user.x + user.width - (q.x + q.width)) <= 1, 'queued bubbles keep the user side')
  const desktop = await shot(page, 'composer-queued-light')

  // Take back puts them in front of the draft.
  await input.fill('mine')
  await page.getByTestId('queued-take-back').click()
  await page.waitForFunction(() => document.querySelector('[data-testid="composer-input"]').value.startsWith('turn left'), null, { timeout: 5000 })
  assert.equal(await input.inputValue(), QUEUE.steering[0] + '\n\n' + QUEUE.followUp[0] + '\n\nmine')
  // Alt+Up in the input does the same.
  await input.fill('')
  await input.press('Alt+ArrowUp')
  await page.waitForFunction(() => document.querySelector('[data-testid="composer-input"]').value !== '', null, { timeout: 5000 })
  assert.equal(await input.inputValue(), QUEUE.steering[0] + '\n\n' + QUEUE.followUp[0])
  assert.deepEqual(errors, [])
  await context.close()

  const shots = [desktop]
  for (const [name, viewport, scheme] of [
    ['composer-queued-dark', { width: 1440, height: 900 }, 'dark'],
    ['composer-queued-phone-light', { width: 390, height: 844 }, 'light'],
    ['composer-queued-phone-dark', { width: 390, height: 844 }, 'dark'],
  ]) {
    const p = await queuePage(viewport, scheme)
    const bubble = await p.page.getByTestId('queued-message').last().boundingBox()
    assert.ok(bubble.x >= 0 && bubble.x + bubble.width <= viewport.width, name + ': bubble leaves the screen')
    await p.page.getByTestId('queued-take-back').waitFor()
    shots.push(await shot(p.page, name))
    assert.deepEqual(p.errors, [])
    await p.context.close()
  }
  console.log('screenshots', ...shots)
})
