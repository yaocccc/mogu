// The input box against the fake Pi: completion, model panel, steering and
// stopping a run, attachments, phone layout and dark theme, the controls in
// the box and the state under it (context ring, Git, hints) at every
// conversation width, read-only, and queued messages (shown in the
// conversation only) with Take back.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { mkdir, readFile, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { assertExpandedInsets, browserFixture, env, pairedInto, pairPage, pickWidth, poll, send, sendSettled, shot, startDraft } from './helpers.mjs'
import { routeRPC } from './rpc.mjs'

// A file in the sandbox project for "@" completion (never the repository).
const proj = process.env.MOGU_E2E ? join(process.env.MOGU_E2E, 'proj') : ''

const site = browserFixture(async () => {
  if (proj) {
    await mkdir(join(proj, 'src'), { recursive: true })
    await writeFile(join(proj, 'src', 'hello.ts'), 'export const hello = 1\n')
  }
})

const options = (page) => page.locator('[data-testid="completion"] [role="option"]')
const footer = (page) => page.getByTestId('model-button')

test('disconnecting an untouched second page preserves the first page’s draft', async () => {
  const { context, page, errors } = await site.open()
  try {
    const other = await context.newPage()
    await other.goto(site.base)
    await pairedInto(other, env.url)
    const text = 'Unsent on the first page'
    await page.getByTestId('composer-input').fill(text)
    for (const p of [page, other]) {
      await p.getByTestId('open-settings').click()
      await p.getByTestId('settings-tab-connection').click()
      await p.getByTestId('disconnect').click()
      await p.getByTestId('composer-input').waitFor({ state: 'hidden' })
    }
    await page.reload()
    await pairedInto(page, env.url)
    // Project drafts are restored when projects.list selects the directory,
    // not when the connection opens. Check the value once, without polling it.
    await page.getByTestId('header-cwd').and(page.getByTitle(proj, { exact: true })).waitFor({ timeout: 15000 })
    // The untouched page may have saved Home as the last view.
    if (await page.getByTestId('home').isVisible()) await startDraft(page)
    assert.equal(await page.getByTestId('composer-input').inputValue(), text)
    assert.deepEqual(errors, [])
  } finally { await context.close() }
})

/** modelIs waits for the model control (and, if given, the thinking control) to show these values. */
async function modelIs(page, model, thinking) {
  await page.waitForFunction(
    ([m, l]) =>
      document.querySelector('[data-testid="model-name"]')?.textContent?.trim() === m &&
      (!l || document.querySelector('[data-testid="model-thinking"]')?.textContent?.trim() === l),
    [model, thinking],
    { timeout: 10000 },
  )
}

test('completion, model panel, steering and stopping', async () => {
  const { context, page, errors } = await site.open()
  const input = page.getByTestId('composer-input')
  await sendSettled(page, 'hi')
  await page.getByTestId('header-ctx').waitFor({ timeout: 10000 })
  await modelIs(page, 'fixture-model', 'medium')

  // The terminal text precedes settlement and the daemon's action grants.
  await page.getByTestId('stop').waitFor({ state: 'hidden', timeout: 10000 })
  // "/" lists client commands (and Pi's, none here).
  await input.fill('/')
  await page.getByTestId('completion').waitFor()
  await page.locator('[data-testid="completion"] [data-label="/compact"]').waitFor({ timeout: 10000 })
  const labels = await options(page).evaluateAll((els) => els.map((e) => e.getAttribute('data-label')))
  for (const want of ['/new', '/model', '/compact', '/abort']) assert.ok(labels.includes(want), want + ' missing in ' + labels)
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
  // The fixture may still be appending the final line.
  const nativeLog = async () => (await readFile(join(process.env.MOGU_E2E, 'wire.jsonl'), 'utf8'))
    .split('\n').slice(0, -1).map(line => JSON.parse(line))
  const nativeSettings = async () => (await nativeLog()).filter(r => r.kind === 'settings_at_prompt')
  const initial = await nativeSettings()
  await input.fill('/model')
  await input.press('Enter')
  await page.getByTestId('model-panel').waitFor()
  await page.locator('[data-model="fixture-second"]').waitFor({ timeout: 5000 })
  assert.equal(await page.getByTestId('backend-filters').count(), 0, 'single backend needs no filter')
  assert.equal(await page.locator('[role="option"][aria-selected="true"]').getAttribute('data-model'), 'fixture-model')
  await page.getByTestId('model-panel').getByRole('slider').press('End')
  await page.waitForFunction(() => document.querySelector('[data-testid="model-thinking"]')?.textContent?.trim() === 'high', null, { timeout: 10000 })
  await page.getByTestId('thinking-levels').locator('input[aria-valuetext="high"]').waitFor({ timeout: 5000 })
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

  // Keep streaming through the layout checks until Escape stops the turn.
  const from = (await nativeLog()).length
  await send(page, '/mogu-stream-until-abort')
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
  const [model, stop, submit] = await Promise.all(['model-button', 'stop', 'send'].map(id => page.getByTestId(id).boundingBox()))
  assert.deepEqual([stop.x - model.x - model.width, submit.x - stop.x - stop.width], [6, 6], 'desktop action gaps')
  assert.equal(await page.getByTestId('tab-state').count(), 0)
  assert.equal(await page.getByTestId('footer-hint').count(), 0)
  const working = await shot(page, 'composer-working')
  await input.press('Escape')
  await page.getByTestId('stop').waitFor({ state: 'hidden', timeout: 10000 })
  const turn = await poll(async () => {
    const rows = (await nativeLog()).slice(from).filter(r => r.pid === settings[0].pid)
    return rows.some(r => r.event?.type === 'agent_settled' && r.event.aborted) && rows
  }, 5000, 'Escape did not abort the streaming turn')
  const commands = turn.map(r => r.command).filter(c => c?.type === 'prompt' || c?.type === 'abort')
  assert.deepEqual(commands.map(c => c.streamingBehavior ?? c.type), ['prompt', 'steer', 'abort'])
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
  const phone = await site.open({ width: 390, height: 844 })
  const input = phone.page.getByTestId('composer-input')
  await input.click()
  await input.type('first line')
  await input.press('Shift+Enter')
  await input.type('second line')
  assert.equal(await input.inputValue(), 'first line\nsecond line')
  await footer(phone.page).click()
  const panel = phone.page.getByTestId('model-panel')
  await panel.waitFor()
  assert.equal(await panel.locator('header, button[aria-label="Close"], button[aria-label="关闭"]').count(), 0)
  await phone.page.waitForTimeout(400)
  const mobile = await shot(phone.page, 'composer-mobile-panel')
  const box = await phone.page.getByTestId('model-panel').boundingBox()
  assert.ok(box && box.x >= 0 && box.x + box.width <= 390, 'panel leaves the screen: ' + JSON.stringify(box))
  await phone.page.keyboard.press('Escape')
  await phone.page.getByTestId('model-panel').waitFor({ state: 'hidden' })
  const mobileInput = await shot(phone.page, 'composer-mobile')
  assert.deepEqual(phone.errors, [])
  await phone.context.close()

  const dark = await site.open({ width: 1440, height: 900 }, { colorScheme: 'dark' })
  await sendSettled(dark.page, 'hello dark')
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

async function assertRoundCorners(page) {
  const corners = await page.evaluate(() => ['[data-testid="composer-box"]', '[data-role="user"] .bg-user'].map(selector => {
    const s = getComputedStyle(document.querySelector(selector))
    return [s.borderTopLeftRadius, s.borderTopRightRadius, s.borderBottomLeftRadius, s.borderBottomRightRadius]
  }))
  for (const radii of corners) assert.ok(radii.every(r => r === radii[0]))
  // The composer keeps the same corners at every height; bubbles stay round.
  assert.deepEqual(corners[0], Array(4).fill('23px'))
  assert.ok(parseFloat(corners[1][0]) >= 25)
}

/** The composer's corner radius, as drawn (never clipped by its height). */
const composerRadius = (page) => page.getByTestId('composer-box').evaluate(el => {
  const r = parseFloat(getComputedStyle(el).borderTopLeftRadius)
  return Math.min(r, el.offsetHeight / 2)
})

test('controls in the box, desktop metrics around it, no idle run metrics on phones', async () => {
  const { context, page, errors } = await site.open()
  await sendSettled(page, 'hi status')
  const header = page.getByTestId('main-header')
  const ctx = header.getByTestId('header-ctx')
  await ctx.waitFor({ timeout: 10000 })
  await page.locator('[data-testid="working"][data-state="done"]').waitFor({ timeout: 10000 })
  const box = page.getByTestId('composer-box')
  const status = page.getByTestId('composer-status')
  const draft = page.getByTestId('composer-input')
  assert.equal(await draft.getAttribute('placeholder'), 'Send a message')
  const height = (await box.boundingBox()).height
  assert.equal(height, 50)
  await draft.fill('first line')
  assert.equal((await box.boundingBox()).height, height)
  const anchor = await page.getByTestId('send').boundingBox()
  assert.equal(await composerRadius(page), 23, 'one line')
  await draft.press('Shift+Enter')
  await draft.pressSequentially('second line')
  assert.ok((await box.boundingBox()).height > height)
  assert.equal(await composerRadius(page), 23, 'several lines keep the corners')
  assert.ok(await draft.evaluate(el => el.scrollHeight === el.clientHeight && el.clientHeight >= 2 * parseFloat(getComputedStyle(el).lineHeight)))
  assert.equal((await page.getByTestId('send').boundingBox()).y, anchor.y)
  await draft.fill('wrapped words '.repeat(24))
  await page.waitForFunction(() => document.querySelector('[data-testid="composer-input"]').clientHeight >= 72)
  await assertExpandedInsets(page, 19, 9)
  await shot(page, 'composer-wrapped')
  await draft.fill('short')
  await page.waitForFunction(h => document.querySelector('[data-testid="composer-box"]').offsetHeight === h, height)
  await draft.fill('')
  await draft.blur()
  assert.equal((await box.boundingBox()).height, height)
  // Inside the box only things you act on; the environment is under it.
  const [attach, input, model, sendButton] = await Promise.all(
    ['attach', 'composer-input', 'model-button', 'send'].map(id => box.getByTestId(id).boundingBox()))
  assert.ok(attach.x + attach.width <= input.x && input.x + input.width <= model.x && model.x + model.width <= sendButton.x)
  const caretStart = input.x + await draft.evaluate(el => parseFloat(getComputedStyle(el).paddingLeft))
  assert.equal(caretStart - (attach.x + attach.width), 6)
  assert.equal(attach.x - (await box.boundingBox()).x, 9, 'compact left inset including border')
  assert.equal(sendButton.x - model.x - model.width, 6, 'model and Send gap')
  assert.equal(await box.locator('button').count(), 3)
  assert.equal(await footer(page).getByTestId('model-thinking').count(), 1)
  assert.equal(await page.getByTestId('footer-hint').count(), 0)
  assert.equal(await status.getByTestId('header-ctx').count(), 0)
  assert.equal(await header.getByTestId('header-backend').count(), 0)
  assert.equal(await ctx.locator('svg').count(), 1, 'one context icon')
  assert.equal(await ctx.locator('svg circle').count(), 0, 'no progress ring')
  assert.equal(await ctx.getAttribute('data-level'), 'ok')
  const usage = await ctx.boundingBox()
  const trigger = await header.getByTestId('header-menu').boundingBox()
  const bar = await header.boundingBox()
  assert.ok(near(usage.y + usage.height / 2, trigger.y + trigger.height / 2))
  assert.ok(trigger.x + trigger.width < usage.x && near(usage.x + usage.width + 12, bar.x + bar.width), 'context stays at the right edge')
  await ctx.hover()
  await page.getByRole('tooltip').waitFor({ timeout: 3000 })
  assert.match(await page.getByRole('tooltip').innerText(), /200,000/)
  assert.equal(await ctx.evaluate(el => getComputedStyle(el).cursor), 'pointer')
  await ctx.focus()
  await page.keyboard.press('Enter')
  const usageDialog = page.getByRole('dialog', { name: 'Context' })
  await usageDialog.waitFor({ timeout: 3000 })
  assert.match(await usageDialog.innerText(), /200,000 tokens/)
  await page.keyboard.press('Escape')
  await usageDialog.waitFor({ state: 'detached' })
  await assertRoundCorners(page)
  const shots = [await shot(page, 'composer-idle-light')]

  for (const width of ['760', '1200', '900']) {
    await pickWidth(page, width)
    await page.waitForTimeout(250)
    const l = await layout(page)
    for (const k of ['column', 'box', 'working']) {
      assert.ok(near(l[k].left, l.messages.left) && near(l[k].right, l.messages.right), `${width}: ${k} is not aligned: ` + JSON.stringify(l))
    }
    if (l.status.right > l.status.left) assert.ok(l.status.top >= l.box.bottom - 1, width + ': widgets stay below the box')
    assert.ok(l.working.bottom <= l.box.top + 1, width + ': the working line is not above the box')
    assert.ok(l.overflow <= 0, width + ': sideways scroll')
    if (width !== '900') shots.push(await shot(page, 'composer-width-' + width))
  }
  assert.deepEqual(errors, [])
  await context.close()

  // Dark idle, and a phone: no standalone status rows or horizontal overflow.
  const dark = await site.open({ width: 1440, height: 900 }, { colorScheme: 'dark' })
  await sendSettled(dark.page, 'hi dark')
  await dark.page.getByTestId('header-ctx').waitFor({ timeout: 10000 })
  shots.push(await shot(dark.page, 'composer-idle-dark'))
  assert.deepEqual(dark.errors, [])
  await dark.context.close()

  const phone = await site.open({ width: 390, height: 844 })
  await sendSettled(phone.page, 'hi phone')
  await phone.page.getByTestId('stop').waitFor({ state: 'hidden' })
  await phone.page.getByTestId('header-ctx').waitFor({ timeout: 5000 })
  await assertRoundCorners(phone.page)
  const p = await layout(phone.page)
  assert.ok(p.overflow <= 0 && p.box.left >= 0 && p.box.right <= 390, 'phone: composer overflows ' + JSON.stringify(p))
  assert.equal(p.status, null)
  assert.equal(p.working, null)
  assert.equal(await phone.page.getByTestId('task-metrics').count(), 0, 'phone: idle run metrics shown')
  shots.push(await shot(phone.page, 'composer-idle-phone'))
  assert.deepEqual(phone.errors, [])
  await phone.context.close()
  console.log('screenshots', ...shots)
})

// The button names the backend only when the catalog lists several.
const sharedSpeed = { sharedSpeed: true, speeds: ['normal', 'fast', 'ultrafast'] }
const second = { routeId: 'other:m', backendId: 'other', backendName: 'Other', model: 'other-model', provider: 'test', available: true }

test('a routed draft shows thinking and zero, one or two Fastmode bolts', async () => {
  const context = await site.browser.newContext({ viewport: { width: 960, height: 720 }, colorScheme: 'light' })
  try {
    // Supply discovery and speed replies without changing the real preference.
    let revision = 1
    await routeRPC(context, site.base, () => ({
      request(f) {
        if (f.method === 'speed.list') return { id: f.id, result: [{ backendId: 'cx', level: 'fast', revision }] }
        if (f.method === 'speed.set') return { id: f.id, result: { ...f.params, revision: ++revision } }
        if (f.method === 'models.preview') return { id: f.id, result: { thinking: 'medium', defaultRoute: 'cx:m', routes: [{ ...sharedSpeed, routeId: 'cx:m', backendId: 'cx', backendName: 'Codex', model: 'fixture-model', name: 'Fixture model', provider: 'openai-codex', available: true, thinking: ['low', 'medium', 'high'] }] } }
      },
    }))
    const page = await context.newPage()
    await pairPage(page, site.base)
    // The initial preview without a project is replaced when projects.list resolves.
    await page.getByTestId('header-cwd').and(page.getByTitle(proj, { exact: true })).waitFor({ timeout: 15000 })
    const bolts = footer(page).getByTestId('model-fast').locator('svg')
    await bolts.first().waitFor()
    assert.equal(await bolts.count(), 1)
    const bolt = await bolts.first().boundingBox()
    assert.equal(bolt.width, 12)
    // The only backend is not named.
    assert.equal(await footer(page).getByTestId('model-backend').count(), 0)
    assert.doesNotMatch(await footer(page).innerText(), /·/)
    const color = id => page.getByTestId(id).evaluate(el => getComputedStyle(el).color)
    assert.notEqual(await color('model-name'), await color('model-thinking'))
    assert.ok(bolt.x + bolt.width <= (await page.getByTestId('model-name').boundingBox()).x)
    assert.doesNotMatch(await footer(page).innerText(), /x2\.5/)
    await footer(page).click()
    const fast = page.getByTestId('fastmode').locator('[aria-pressed="true"]')
    assert.equal((await fast.textContent()).trim(), 'fast x2.5')
    // A fresh routed draft prefers high even when the preview reports medium.
    const slider = page.getByTestId('model-panel').getByRole('slider')
    assert.equal(await slider.getAttribute('aria-valuetext'), 'high')
    await slider.click() // middle of the three stops
    assert.equal(await slider.getAttribute('aria-valuetext'), 'medium')
    assert.equal((await fast.textContent()).trim(), 'fast x2.5')
    assert.equal(await page.getByTestId('backend-filters').count(), 0)
    await shot(page, 'route-single-fast')
    // Dragging previews a stop; only release updates the selected level.
    const { x, y, width, height } = await slider.boundingBox()
    await page.mouse.move(x + width / 2, y + height / 2)
    await page.mouse.down()
    await page.mouse.move(x + 10, y + height / 2, { steps: 5 })
    assert.equal(await slider.getAttribute('aria-valuetext'), 'low')
    const thinking = page.getByTestId('model-thinking')
    assert.equal((await thinking.textContent()).trim(), 'medium')
    await page.mouse.up()
    assert.equal((await thinking.textContent()).trim(), 'low')
    await page.locator('[data-speed="ultrafast"]').click()
    await bolts.nth(1).waitFor()
    assert.equal(await bolts.count(), 2)
    await shot(page, 'route-ultrafast')
    await page.locator('[data-speed="normal"]').click()
    await bolts.first().waitFor({ state: 'detached' })
    assert.equal(await bolts.count(), 0)
  } finally { await context.close() }
})

test('full model name, speed and thinking fit at desktop and phone widths', async () => {
  const context = await site.browser.newContext({ viewport: { width: 1280, height: 800 } })
  const model = 'research/very-long-model-identifier-for-extended-context-2026-04-15'
  try {
    await routeRPC(context, site.base, () => ({
      request(f) {
        if (f.method === 'speed.list') return { id: f.id, result: [{ backendId: 'cx', level: 'ultrafast', revision: 1 }] }
        if (f.method === 'models.preview') return { id: f.id, result: { defaultRoute: 'cx:m', routes: [
          { ...sharedSpeed, routeId: 'cx:m', backendId: 'cx', backendName: 'Codex', model, provider: 'openai-codex', available: true, thinking: ['low', 'high'] },
          second,
        ] } }
      },
    }))
    const page = await context.newPage()
    await pairPage(page, site.base)
    await modelIs(page, model, 'high')
    await footer(page).getByTestId('model-fast').waitFor()
    for (const width of [1280, 390, 320, 960]) {
      await page.setViewportSize({ width, height: 800 })
      if (width < 768) {
        // Long model names stay readable in the toolbar even when the editor loses focus.
        await page.evaluate(() => document.activeElement?.blur())
        await page.getByTestId('composer-status').waitFor({ state: 'detached' })
        assert.ok(await page.getByTestId('model-name').evaluate(el => el.clientHeight > parseFloat(getComputedStyle(el).lineHeight)), 'wrapped at ' + width)
        assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'sideways scroll at ' + width)
      }
      await page.waitForFunction(() => document.querySelector('[data-testid="composer-input"]').clientWidth >= 96)
      // With several backends the selected one is named, left of the speed bolts.
      const backend = page.getByTestId('model-backend')
      assert.equal(await backend.innerText(), 'Codex')
      if (width === 1280) {
        const label = await backend.boundingBox(), bolt = await footer(page).getByTestId('model-fast').boundingBox()
        assert.ok(label.width > 0 && label.x + label.width <= bolt.x, JSON.stringify({ label, bolt }))
      }
      assert.equal(await page.getByTestId('model-name').innerText(), model)
      assert.equal(await page.getByTestId('model-thinking').innerText(), 'high')
      assert.equal(await footer(page).locator('svg').count(), 2)
      const fits = await page.evaluate(() => ['composer-box', 'model-button', 'model-backend', 'model-name', 'model-thinking', 'send'].every(id => {
        const el = document.querySelector('[data-testid="' + id + '"]')
        const r = el.getBoundingClientRect()
        return r.width > 0 && r.left >= 0 && r.right <= innerWidth && el.scrollWidth <= el.clientWidth && el.scrollHeight <= el.clientHeight
      }))
      assert.ok(fits, 'unclipped controls at ' + width)
      await shot(page, 'composer-full-model-' + width)
    }
  } finally { await context.close() }
})

test('320px: a long backend and speed icons leave room for the model beside Stop', async t => {
  const { context, page } = await site.open({ width: 320, height: 420 }, { routeRPC: () => ({
    response(f) {
      const meta = snapshotOrPatchMeta(f)
      if (meta?.phase === 'live') {
        meta.speed = 'ultrafast'
        return f
      }
      if (!f.result?.routes) return
      for (const route of f.result.routes) Object.assign(route, sharedSpeed, { backendName: 'Codex 工作帐号', provider: 'openai-codex' })
      f.result.routes.push(second)
      return f
    },
  }) })
  t.after(() => context.close())
  await send(page, '/mogu-stream-until-abort')
  await page.getByTestId('stop').waitFor({ timeout: 10000 })
  await modelIs(page, 'fixture-model', 'medium')
  assert.equal(await page.getByTestId('model-backend').innerText(), 'Codex 工作帐号')
  assert.equal(await page.getByTestId('model-fast').locator('svg').count(), 2)
  const name = await page.getByTestId('model-name').evaluate(el => ({
    fits: el.clientWidth > 0 && el.scrollWidth <= el.clientWidth,
    lines: el.clientHeight / parseFloat(getComputedStyle(el).lineHeight),
  }))
  const button = await footer(page).boundingBox()
  const stop = await page.getByTestId('stop').boundingBox()
  assert.ok(name.fits && name.lines <= 2, JSON.stringify(name))
  assert.ok(button.x + button.width <= stop.x)
  await page.getByTestId('stop').click()
  await page.getByTestId('stop').waitFor({ state: 'hidden', timeout: 10000 })
})

function snapshotOrPatchMeta(f) {
  if (f.result?.meta && 'revision' in f.result) return f.result.meta
  if (f.event === 'session.patch') return f.data?.meta
}

test('a read-only session: controls are off, the reason is shown', async () => {
  // The fake Pi never runs under another writer: mark every snapshot read-only.
  const { context, page, errors } = await site.open({ width: 1440, height: 900 }, { routeRPC: () => ({
    response(f) {
      const meta = snapshotOrPatchMeta(f)
      if (meta?.file) {
        Object.assign(meta, { readOnly: true, owner: 'pi (pid 4242)',
          git: { branch: 'feature/long-branch-name-for-layout', changedFiles: 3, addedLines: 12, deletedLines: 4, linesKnown: true },
        })
        return f
      }
    },
  }) })
  await send(page, 'hi readonly')
  await page.waitForFunction(() => document.querySelector('[data-testid="composer-input"]')?.disabled, null, { timeout: 15000 })
  assert.match(await page.getByTestId('composer-input').getAttribute('placeholder'), /Read-only/)
  assert.equal(await page.getByTestId('model-button').isDisabled(), true)
  assert.equal(await page.getByTestId('attach').isDisabled(), true)
  assert.equal(await page.getByTestId('footer-hint').count(), 0, 'hints for a box you cannot type in')
  const header = page.getByTestId('main-header')
  const branch = header.getByTestId('header-branch')
  await header.getByTestId('header-ctx').waitFor({ timeout: 10000 })
  assert.match(await branch.getAttribute('title'), /feature\/long-branch-name-for-layout/)
  assert.match(await branch.getByTestId('header-git-changes').innerText(), /\+12\s*−4/)
  const s = await shot(page, 'composer-readonly')
  await page.setViewportSize({ width: 768, height: 720 })
  const git = await branch.boundingBox()
  const ctx = await header.getByTestId('header-ctx').boundingBox()
  assert.ok(git.x + git.width <= 768)
  assert.equal(git.x - (ctx.x + ctx.width), 16, 'context and Git keep 16px apart')
  await shot(page, 'composer-header-git-768')
  // Phones show Git too: one row, the branch truncates first, 16px from the
  // visible context text (the button's own padding counts).
  for (const width of [390, 320]) {
    await page.setViewportSize({ width, height: 844 })
    await header.getByTestId('show-sidebar').waitFor()
    await page.evaluate(() => new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r))))
    const layout = await header.evaluate(h => {
      const r = s => h.querySelector(s).getBoundingClientRect()
      const b = r('[data-testid="header-branch"]'), name = h.querySelector('[data-testid="header-branch-name"]')
      return {
        overflow: Math.max(h.scrollWidth - h.clientWidth, document.documentElement.scrollWidth - innerWidth),
        gap: b.left - r('[data-testid="header-ctx"] > span').right,
        right: b.right, top: b.top, ctxTop: r('[data-testid="header-ctx"]').top, title: r('[data-testid="tab-title"]').width,
        project: r('[data-testid="header-project"]').width,
        truncated: name.clientWidth > 0 && name.scrollWidth > name.clientWidth,
        cursor: getComputedStyle(h.querySelector('[data-testid="header-branch"]')).cursor,
      }
    })
    assert.ok(layout.overflow <= 0 && layout.right <= width, JSON.stringify(layout))
    assert.ok(Math.abs(layout.top - layout.ctxTop) <= 1 && layout.title >= 12 && layout.project >= 12,
      'one row with room for title and project: ' + JSON.stringify(layout))
    assert.ok(Math.abs(layout.gap - 16) <= 1, 'phone gap ' + layout.gap)
    assert.ok(layout.truncated && layout.cursor === 'pointer')
    assert.match(await branch.getByTestId('header-git-changes').innerText(), /\+12\s*−4/)
    assert.ok(await header.getByTestId('header-ctx').isVisible())
  }
  assert.deepEqual(errors, [])
  console.log('screenshots', s)
  await context.close()
})

/**
 * queuePage opens a page whose daemon traffic gets a fixed queue: the fake Pi
 * has no native queue here. Advertise the queue and the live owner's grant
 * together on snapshots and patches, and answer session.dequeue with both lists.
 */
const QUEUE = { steering: ['turn left at the next step'], followUp: ['then summarise what changed'] }
async function queuePage(viewport, colorScheme) {
  const withdrawals = []
  const opened = await site.open(viewport, { colorScheme, routeRPC: () => {
    const dequeues = new Set()
    return {
      request(f) {
        if (f.method === 'session.dequeue') {
          withdrawals.push(f.params)
          dequeues.add(f.id)
        }
      },
      response(f) {
        if (dequeues.delete(f.id)) return { id: f.id, result: QUEUE }
        const meta = snapshotOrPatchMeta(f)
        if (meta?.phase === 'live') {
          Object.assign(meta, QUEUE, { actions: { ...meta.actions, dequeue: true } })
          return f
        }
      },
    }
  } })
  const { page } = opened
  await sendSettled(page, 'hi queue')
  await page.getByTestId('queued-message').first().waitFor({ timeout: 10000 })
  return { ...opened, withdrawals }
}

test('queued messages: in the conversation only, one style, Take back and Alt+Up', async () => {
  const { context, page, errors, withdrawals } = await queuePage({ width: 1440, height: 900 }, 'light')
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
  assert.equal(withdrawals.length, 2)
  assert.equal(withdrawals[0].target.phase, 'live')
  assert.deepEqual(withdrawals[1], withdrawals[0])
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
