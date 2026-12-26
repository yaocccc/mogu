// The input box on a touch phone (isMobile + hasTouch): the return key adds a
// line and only the Send button sends, controls are thumb sized, the text is
// 16px (no iOS zoom on focus), long drafts, many images and the completion
// list scroll inside a short visible viewport (soft keyboard open) while
// Send stays on screen, and nothing overflows at 320px in Chinese. A desktop
// keeps Enter to send, and ↑/↓ in an empty input recall sent messages.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { assertExpandedInsets, browserFixture, closeSettings, observeSubmissions, pairPage, poll, send, shot } from './helpers.mjs'
import { observeRPC } from './rpc.mjs'

const site = browserFixture()

async function phone(width, locale = 'en-US', height = 844, onSocket) {
  const context = await site.browser.newContext({
    viewport: { width, height },
    deviceScaleFactor: 1,
    isMobile: true,
    hasTouch: true,
    colorScheme: 'light',
    locale,
  })
  const page = await context.newPage()
  const errors = []
  page.on('pageerror', (e) => errors.push(String(e)))
  page.on('console', (m) => m.type() === 'error' && errors.push(m.text()))
  if (onSocket) await observeRPC(page, site.base, onSocket)
  await pairPage(page, site.base)
  await page.getByTestId('composer-input').waitFor({ timeout: 15000 })
  return { context, page, errors }
}

const box = (page, id) => page.getByTestId(id).boundingBox()
async function assertTwoRows(page) {
  const [input, attach, model, send] = await Promise.all(
    ['composer-input', 'attach', 'model-button', 'send'].map(id => box(page, id)))
  assert.ok(input.y + input.height <= Math.min(attach.y, model.y, send.y), 'editor above the toolbar')
  assert.ok(input.x <= attach.x && input.x + input.width >= send.x + send.width, 'editor spans the toolbar')
  assert.ok(attach.x + attach.width <= model.x && model.x + model.width <= send.x, 'separate touch targets')
}
const userTurns = (page, text) => page.getByText(text, { exact: true }).count()
const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==', 'base64')

test('touch phone: return adds a line, Send sends, controls fit a thumb', { timeout: 90000 }, async () => {
  const { calls: prompts, completed, onSocket } = observeSubmissions()
  const { context, page, errors } = await phone(390, 'en-US', 844, onSocket)
  const shots = []
  const input = page.getByTestId('composer-input')
  assert.equal(await input.evaluate((el) => getComputedStyle(el).fontSize), '16px', 'iOS zooms on focus below 16px')
  assert.equal(await input.getAttribute('enterkeyhint'), 'enter')
  assert.equal(await page.getByTestId('send').getAttribute('title'), 'Send')

  const model = page.getByTestId('model-button')
  const idleHeight = (await box(page, 'composer-box')).height
  assert.equal(idleHeight, 90, 'phone editor and toolbar')
  await assertTwoRows(page)
  assert.equal(await page.getByTestId('composer-status').count(), 0)
  assert.deepEqual(await model.evaluate(el => [el.offsetHeight, el.clientHeight, getComputedStyle(el).backgroundClip]),
    [40, 34, 'padding-box'], 'model matches the visible send circle with a full touch target')
  // The drawn corner radius (a radius larger than half the height is clipped).
  const corner = () => page.getByTestId('composer-box').evaluate(el => Math.min(parseFloat(getComputedStyle(el).borderTopLeftRadius), el.offsetHeight / 2))
  assert.equal(await corner(), 23)
  await input.tap()
  await assertTwoRows(page)
  assert.equal((await box(page, 'composer-box')).height, idleHeight, 'focus keeps the same layout')
  // Return types a new line, nothing is sent.
  await input.fill('line one')
  assert.equal((await box(page, 'composer-box')).height, idleHeight)
  const sendY = (await box(page, 'send')).y
  await input.press('Enter')
  await input.pressSequentially('line two')
  assert.equal(await input.inputValue(), 'line one\nline two')
  await page.waitForTimeout(300)
  assert.equal(await page.getByTestId('composer-input').inputValue(), 'line one\nline two', 'Enter sent on a touch phone')

  for (const id of ['attach', 'send', 'model-button']) {
    const b = await box(page, id)
    assert.ok(b && b.height >= 40 && b.width >= 40, `${id} is too small: ` + JSON.stringify(b))
  }

  const expanded = (await box(page, 'composer-box')).height
  assert.ok(expanded > idleHeight)
  assert.equal(await corner(), 23, 'multiline drafts keep the same corners')
  await assertExpandedInsets(page, 22, 7)
  assert.equal((await box(page, 'send')).y, sendY)
  assert.ok(await input.evaluate(el => el.scrollHeight === el.clientHeight && el.clientHeight >= 2 * parseFloat(getComputedStyle(el).lineHeight)))
  await input.blur()
  assert.equal((await box(page, 'composer-box')).height, expanded, 'blur keeps a multiline draft expanded')
  assert.equal(await input.inputValue(), 'line one\nline two', 'blur keeps the draft')
  assert.ok(await input.evaluate(el => el.clientHeight >= 48 && el.scrollHeight === el.clientHeight))
  await assertTwoRows(page)

  // Send without refocusing the input.
  assert.equal((await box(page, 'send')).width, 40)
  assert.equal((await page.getByTestId('send').locator('svg').boundingBox()).width, 16)
  assert.equal((await page.getByTestId('attach').locator('svg').boundingBox()).width, 14)
  await page.getByTestId('send').tap()
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  await page.getByTestId('stop').waitFor({ state: 'hidden', timeout: 10000 })
  assert.equal(await input.inputValue(), '')

  // Send with the editor focused. Stop stays thumb sized while the task runs.
  await input.fill('/mogu-stream-until-abort')
  await page.getByTestId('send').tap()
  await page.getByTestId('stop').waitFor({ timeout: 10000 })
  assert.equal(await input.inputValue(), '')
  // Stop can appear during dispatch; wait for native streaming.
  await page.getByTestId('transcript').getByText('slow2').first().waitFor({ timeout: 10000 })
  // The same Send button adds input to this turn.
  assert.equal(await input.getAttribute('placeholder'), 'Send a message')
  await input.fill('from phone')
  assert.equal(await page.getByTestId('send').getAttribute('title'), 'Send')
  assert.equal(await page.getByTestId('steer').count(), 0)
  await page.getByTestId('send').tap()
  await poll(() => prompts.some(p => p.text === 'from phone' && completed.has(p.operationId)), 10000, 'busy Send not handled')
  assert.equal(await input.inputValue(), '')
  const direct = prompts.filter(p => p.text === 'from phone')
  assert.equal(direct.length, 1)
  assert.ok(!('intent' in direct[0]))
  const running = prompts.find(p => p.text === '/mogu-stream-until-abort')
  assert.ok(running?.routeId)
  assert.equal(direct[0].session, running.session)
  assert.equal(direct[0].routeId, running.routeId)
  assert.equal(direct[0].thinking, running.thinking)
  assert.equal(direct[0].speed, undefined)
  assert.ok(await page.getByTestId('stop').isVisible(), 'the run goes on')
  // Send kept the editor focused; one tap on the model still opens its panel.
  assert.ok(await input.evaluate(el => el === document.activeElement))
  await model.tap()
  await page.getByTestId('model-panel').waitFor({ timeout: 3000 })
  await page.keyboard.press('Escape')
  await page.getByTestId('model-panel').waitFor({ state: 'detached', timeout: 3000 })
  await page.evaluate(() => document.activeElement.blur())
  assert.equal(await page.getByRole('button', { name: 'Next', exact: true }).count(), 0)
  assert.ok(await model.isVisible())
  await page.getByTestId('header-menu').tap()
  await page.getByTestId('header-menu-daemon').waitFor()
  for (const id of ['tab-state', 'run-details', 'composer-status', 'turn-stats', 'working']) {
    assert.equal(await page.getByTestId(id).count(), 0, 'no phone run details: ' + id)
  }
  await page.keyboard.press('Escape')
  const stats = page.getByTestId('task-stats')
  await stats.waitFor({ timeout: 4000 })
  assert.match(await stats.innerText(), /^\d+ turns?/)
  const left = await box(page, 'task-stats')
  const right = await box(page, 'header-ctx')
  assert.ok(left.x < 30 && right.x + right.width >= 360 && right.y < 56, 'stats below, context in the header')
  assert.equal(await page.getByTestId('task-context').count(), 0, 'no duplicate context below')
  const ctx = page.getByTestId('header-ctx')
  assert.match(await ctx.innerText(), /^\d+(?:\.\d+)?%$/)
  assert.equal(await ctx.locator('svg').count(), 1)
  assert.ok(right.width >= 40 && right.height >= 40)
  const detail = page.getByTestId('header-ctx-detail')
  await ctx.tap()
  await detail.waitFor({ timeout: 3000 })
  assert.match(await detail.innerText(), /Context.*%\s+[\d,]+ \/ [\d,]+ tokens/)
  shots.push(await shot(page, 'mobile-header-context'))
  await page.getByRole('dialog', { name: 'Context' }).locator('[data-close]').tap()
  await detail.waitFor({ state: 'detached' })
  await page.getByTestId('task-time').tap({ timeout: 4000 })
  assert.equal(await page.getByTestId('run-details').count(), 0)
  assert.equal(await page.getByTestId('task-metrics').getAttribute('role'), 'status')
  assert.equal(await model.getByTestId('model-name').innerText(), 'fixture-model')
  assert.ok(await model.getByTestId('model-thinking').isVisible())
  await assertTwoRows(page)
  assert.equal((await box(page, 'composer-box')).height, idleHeight, 'Stop fits the second row')
  const stop = await box(page, 'stop')
  const busySend = await box(page, 'send')
  assert.equal(stop.width, 40)
  assert.equal(stop.height, 40)
  const modelRect = await model.boundingBox()
  assert.equal(stop.x - modelRect.x - modelRect.width, 0, 'model and stop touch targets meet without overlapping')
  assert.equal(busySend.x - stop.x - stop.width, 0, 'transparent edges give both pairs a 6px visual gap')
  assert.equal(busySend.width, 40)
  assert.equal(busySend.height, 40)
  assert.equal((await page.getByTestId('stop').locator('span').boundingBox()).width, 10)
  for (const id of ['stop', 'send']) {
    const circle = await page.getByTestId(id).evaluate(el => {
      const style = getComputedStyle(el)
      return [el.clientWidth, style.backgroundClip, parseFloat(style.borderRadius) >= 20]
    })
    assert.deepEqual(circle, [34, 'padding-box', true], id + ' has a smaller circle inside the touch target')
  }
  shots.push(await shot(page, 'mobile-composer-busy'))
  await page.getByTestId('stop').tap()
  await page.getByTestId('stop').waitFor({ state: 'hidden', timeout: 10000 })

  assert.equal(await input.inputValue(), '')
  assert.equal(prompts.filter(p => p.text === 'from phone').length, 1)

  // Soft keyboard open: the visible viewport shrinks to 420px.
  await page.setViewportSize({ width: 390, height: 420 })
  await page.evaluate(() => document.documentElement.style.setProperty('--mg-viewport-height', '420px'))
  await input.tap()
  await input.fill(Array.from({ length: 60 }, (_, i) => 'draft line ' + i).join('\n'))
  await page.waitForTimeout(100)
  const area = await box(page, 'composer-input')
  assert.ok(area.height > 40 && area.height <= 420 * 0.3 + 1, 'long drafts grow up to the keyboard-aware limit')
  await shot(page, 'mobile-composer-long')
  assert.ok(await input.evaluate((el) => el.scrollHeight > el.clientHeight), 'the long draft does not scroll inside the box')
  let sendBox = await box(page, 'send')
  assert.ok(sendBox.y + sendBox.height <= 420, 'Send is under the keyboard: ' + JSON.stringify(sendBox))

  // Many images scroll sideways in their row; Send stays visible.
  await input.fill('')
  const files = Array.from({ length: 8 }, (_, i) => ({ name: `dot${i}.png`, mimeType: 'image/png', buffer: png }))
  await page.getByTestId('file-input').setInputFiles(files)
  await page.waitForFunction(() => document.querySelectorAll('[data-testid="attachments"] img').length === 8, null, { timeout: 10000 })
  const row = await page.getByTestId('attachments').evaluate((el) => ({ sw: el.scrollWidth, cw: el.clientWidth, ox: getComputedStyle(el).overflowX, h: el.getBoundingClientRect().height }))
  assert.ok(row.sw > row.cw && row.ox === 'auto' && row.h < 100, 'images do not scroll in one row: ' + JSON.stringify(row))
  const remove = await page.getByTestId('remove-image').first().boundingBox()
  assert.ok(remove.width >= 28, 'remove is too small: ' + JSON.stringify(remove))
  sendBox = await box(page, 'send')
  assert.ok(sendBox.y + sendBox.height <= 420, 'Send is hidden by the images: ' + JSON.stringify(sendBox))
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'sideways scroll')
  shots.push(await shot(page, 'mobile-composer-images'))
  while (await page.getByTestId('remove-image').count()) await page.getByTestId('remove-image').first().tap()

  // Completion fits the short viewport, scrolls, and a tap inserts.
  await input.fill('/')
  const list = page.locator('[data-testid="completion"] [role="listbox"]')
  await list.waitFor({ timeout: 10000 })
  const l = await list.evaluate((el) => ({ top: el.getBoundingClientRect().top, h: el.clientHeight, sh: el.scrollHeight }))
  assert.ok(l.top >= 0 && l.h <= 420 * 0.35 + 1, 'the list leaves the visible viewport: ' + JSON.stringify(l))
  assert.ok(l.sh > l.h, 'the list does not scroll: ' + JSON.stringify(l))
  shots.push(await shot(page, 'mobile-composer-completion'))
  const option = page.locator('[data-testid="completion"] [role="option"][data-label="/model"]')
  await option.scrollIntoViewIfNeeded()
  await option.tap()
  assert.match(await input.inputValue(), /^\/model/)

  assert.deepEqual(errors, [])
  console.log('screenshots', ...shots)
  await context.close()
})

test('320px phone in Chinese: nothing overflows, controls stay visible', { timeout: 60000 }, async () => {
  const { context, page, errors } = await phone(320, 'zh-CN')
  const input = page.getByTestId('composer-input')
  assert.equal(await input.getAttribute('placeholder'), '发送消息')
  await input.tap()
  await input.fill('这个长句子无需手动换行也会自动折行，输入区始终位于按钮上方。')
  await page.waitForFunction(() => document.querySelector('[data-testid="composer-input"]').clientHeight >= 48)
  await input.fill('你好\n第二行')
  const layout = await page.evaluate(() => {
    const r = (id) => document.querySelector(`[data-testid="${id}"]`)?.getBoundingClientRect().toJSON()
    return { overflow: document.documentElement.scrollWidth - innerWidth, send: r('send'), model: r('model-button'), attach: r('attach'), input: r('composer-input') }
  })
  assert.ok(layout.overflow <= 0, 'sideways scroll: ' + JSON.stringify(layout))
  for (const k of ['send', 'model', 'attach']) assert.ok(layout[k].right <= 320 && layout[k].left >= 0 && layout[k].height >= 40, k + ': ' + JSON.stringify(layout))
  assert.equal(await page.getByTestId('model-name').innerText(), 'fixture-model')
  assert.ok(layout.input.bottom <= layout.attach.top && layout.input.width > layout.send.left - layout.attach.left)
  assert.ok(layout.attach.right <= layout.model.left && layout.model.right <= layout.send.left)
  const shotPath = await shot(page, 'mobile-composer-320-zh')
  await page.getByTestId('send').tap()
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  await page.getByTestId('stop').waitFor({ state: 'hidden', timeout: 10000 })
  // A fresh fixture draft has no selected effort; the session reports medium.
  assert.equal(await page.getByTestId('model-thinking').innerText(), 'medium')
  await shot(page, 'mobile-composer-320-model')

  // Even at 320px, the second row keeps the model and thinking level visible alongside Stop.
  await input.tap()
  await input.fill('/mogu-stream-until-abort')
  await page.getByTestId('send').tap()
  await page.getByTestId('stop').waitFor({ timeout: 10000 })
  await page.evaluate(() => document.activeElement.blur())
  const running = await page.evaluate(() => {
    const r = (id) => document.querySelector(`[data-testid="${id}"]`)?.getBoundingClientRect().toJSON()
    return { overflow: document.documentElement.scrollWidth - innerWidth, box: r('composer-box'), model: r('model-button'), input: r('composer-input'), stop: r('stop'), send: r('send') }
  })
  assert.ok(running.overflow <= 0, 'sideways scroll: ' + JSON.stringify(running))
  await assertTwoRows(page)
  assert.equal(running.input.width, layout.input.width, 'Stop does not narrow the editor')
  assert.ok(running.model.right <= running.stop.left && running.send.right <= 320)
  assert.ok(await page.getByTestId('model-thinking').isVisible())
  assert.ok(await page.getByTestId('model-name').evaluate(el => el.clientWidth > 0 && el.scrollWidth <= el.clientWidth))
  await shot(page, 'mobile-composer-320-running')
  await input.tap()
  assert.equal((await box(page, 'composer-box')).height, running.box.height, 'focus keeps the running toolbar in place')
  assert.equal(await page.getByTestId('model-thinking').innerText(), 'medium')
  await page.getByTestId('stop').tap()
  await page.getByTestId('stop').waitFor({ state: 'hidden', timeout: 10000 })
  assert.deepEqual(errors, [])
  console.log('screenshots', shotPath)
  await context.close()
})

test('wide touch viewport: full toolbar, Enter adds a line, Enter in completion inserts', { timeout: 60000 }, async () => {
  // Pair directly in landscape: the form must scroll to Pair, then the page enters the daemon.
  const { context, page, errors } = await phone(844, 'en-US', 390)
  const input = page.getByTestId('composer-input')
  assert.equal(await page.getByTestId('send').getAttribute('title'), 'Send')
  assert.ok(await page.getByTestId('model-button').isVisible())
  assert.ok(await page.getByTestId('tab-title').isVisible())
  assert.equal(await page.getByTestId('footer-hint').count(), 0)
  await input.tap()
  await input.fill('landscape one')
  await input.press('Enter')
  await input.pressSequentially('two')
  await page.waitForTimeout(300)
  assert.equal(await input.inputValue(), 'landscape one\ntwo', 'Enter sent on a landscape touch phone')

  await input.fill('/mod')
  await page.locator('[data-testid="completion"] [role="listbox"]').waitFor({ timeout: 10000 })
  await input.press('Enter')
  await page.waitForTimeout(300)
  assert.match(await input.inputValue(), /^\/model/, 'Enter in the completion list did not insert')
  assert.equal(await userTurns(page, '/mod'), 0, 'Enter in the completion list sent')
  assert.deepEqual(errors, [])
  await context.close()
})

test('the same widths select the same layout with mouse and touch, including after resize', async t => {
  for (const touch of [false, true]) {
    const { page, context, errors } = touch ? await phone(767) : await site.open({ width: 767, height: 844 })
    t.after(() => context.close())
    const input = page.getByTestId('composer-input')
    await input.fill('short draft')
    await input.blur()
    const drawer = page.getByTestId('show-sidebar')
    for (const [width, height] of [[767, 844], [768, 844], [844, 390], [844, 980], [390, 844]]) {
      const narrow = width < 768
      const label = width + 'x' + height + (touch ? ' touch' : ' mouse')
      await page.setViewportSize({ width, height })
      // The title now exists on both layouts. Wait for the breakpoint change
      // and the line probe's ResizeObserver before measuring the editor.
      await page.getByTestId('composer-status').waitFor({ state: narrow ? 'detached' : 'attached', timeout: 5000 })
      await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
      assert.ok(await page.getByTestId('model-button').isVisible(), label)
      if (narrow) await assertTwoRows(page)
      else assert.equal((await box(page, 'composer-box')).height, 50, label)
      const padding = await page.getByTestId('model-button').evaluate(el => {
        const style = getComputedStyle(el)
        return [style.paddingLeft, style.paddingRight]
      })
      assert.deepEqual(padding, narrow ? ['12px', '12px'] : ['10px', '10px'], label)
      assert.equal(await page.getByTestId('composer-status').count(), narrow ? 0 : 1, label)
      assert.equal(await page.getByTestId('footer-hint').count(), 0, label)
      assert.equal(await drawer.isVisible(), narrow, label)
      assert.equal((await box(page, 'send')).width, narrow ? 40 : 32, label)
      for (const id of ['new-session', 'open-home']) {
        const row = await box(page, id)
        assert.ok(row.height >= (narrow ? 44 : 36) && row.width > 100, label)
      }
      assert.equal(await input.inputValue(), 'short draft', label)
      assert.ok(await page.locator('main').evaluate(el => el.scrollWidth <= el.clientWidth), label + ' overflow')
      if (width === 767) await drawer.click()
    }
    assert.deepEqual(errors, [])
  }
})

test('Appearance saves one Enter preference across resize and reload', async t => {
  for (const mobile of [false, true]) {
    const { context, page, errors } = mobile ? await phone(390) : await site.open()
    t.after(() => context.close())
    const input = page.getByTestId('composer-input')
    const key = mobile ? 'phone' : 'desktop'
    const expected = mobile ? 'send' : 'enter'
    assert.equal(await input.getAttribute('enterkeyhint'), mobile ? 'enter' : 'send')
    if (mobile) await page.getByTestId('show-sidebar').tap()
    await page.getByTestId('open-settings').click()
    const choice = mobile ? 'Send' : 'New line'
    assert.equal(await page.getByRole('radiogroup', { name: 'Enter key' }).count(), 1)
    await page.getByTestId('setting-enter').getByRole('radio', { name: choice, exact: true }).click()
    assert.equal(await page.evaluate(() => localStorage.getItem('mogu.web.v1:pref:enterNewline')), String(!mobile))
    assert.equal(await input.getAttribute('enterkeyhint'), expected)
    await closeSettings(page)
    await page.setViewportSize(mobile ? { width: 844, height: 390 } : { width: 390, height: 844 })
    assert.equal(await input.getAttribute('enterkeyhint'), expected)
    await page.reload()
    await input.waitFor({ timeout: 15000 })
    assert.equal(await input.getAttribute('enterkeyhint'), expected)
    await input.fill('custom ' + key)
    await input.press('Enter')
    if (!mobile) {
      assert.equal(await input.inputValue(), 'custom desktop\n')
      assert.equal(await userTurns(page, 'custom desktop'), 0)
      await page.getByTestId('send').click()
    }
    await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
    assert.equal(await input.inputValue(), '')
    assert.ok(await userTurns(page, 'custom ' + key) >= 1)
    assert.deepEqual(errors, [])
  }
})

test('desktop keeps Enter to send', { timeout: 60000 }, async () => {
  const { context, page, errors } = await site.open({ width: 1440, height: 900 })
  assert.equal(await page.getByTestId('send').getAttribute('title'), 'Send (Enter)')
  await send(page, 'desktop enter')
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  assert.equal(await page.getByTestId('composer-input').inputValue(), '')
  const turns = await userTurns(page, 'desktop enter')
  assert.ok(turns >= 1)
  // ↑ in an empty input recalls the last sent message, ↓ restores the empty draft.
  const input = page.getByTestId('composer-input')
  await input.focus()
  await input.press('ArrowUp')
  assert.equal(await input.inputValue(), 'desktop enter')
  await input.press('ArrowDown')
  assert.equal(await input.inputValue(), '')
  assert.equal(await userTurns(page, 'desktop enter'), turns, 'recall sent a message')
  assert.deepEqual(errors, [])
  await context.close()
})
