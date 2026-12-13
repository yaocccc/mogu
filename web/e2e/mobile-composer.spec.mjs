// The input box on a touch phone (isMobile + hasTouch): the return key adds a
// line and only the Send button sends, controls are thumb sized, the text is
// 16px (no iOS zoom on focus), long drafts, many images and the completion
// list scroll inside a short visible viewport (soft keyboard open) while
// Send stays on screen, and nothing overflows at 320px in Chinese. A desktop
// keeps Enter to send, and ↑/↓ in an empty input recall sent messages.
import { after, before, test } from 'node:test'
import assert from 'node:assert/strict'
import { launch, open, pairPage, send, serve, shot } from './helpers.mjs'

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

async function phone(width, locale = 'en-US', height = 844) {
  const context = await browser.newContext({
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
  await pairPage(page, server.base)
  await page.getByTestId('composer-input').waitFor({ timeout: 15000 })
  return { context, page, errors }
}

const box = (page, id) => page.getByTestId(id).boundingBox()
const userTurns = (page, text) => page.getByText(text, { exact: true }).count()
const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==', 'base64')

test('touch phone: return adds a line, Send sends, controls fit a thumb', { timeout: 90000 }, async () => {
  const { context, page, errors } = await phone(390)
  const shots = []
  const input = page.getByTestId('composer-input')
  assert.equal(await input.evaluate((el) => getComputedStyle(el).fontSize), '16px', 'iOS zooms on focus below 16px')
  assert.equal(await input.getAttribute('enterkeyhint'), 'enter')
  assert.equal(await page.getByTestId('send').getAttribute('title'), 'Send')

  // Return types a new line, nothing is sent.
  await input.tap()
  await input.fill('line one')
  await input.press('Enter')
  await input.pressSequentially('line two')
  assert.equal(await input.inputValue(), 'line one\nline two')
  await page.waitForTimeout(300)
  assert.equal(await page.getByTestId('composer-input').inputValue(), 'line one\nline two', 'Enter sent on a touch phone')

  for (const id of ['attach', 'send', 'model-button']) {
    const b = await box(page, id)
    assert.ok(b && b.height >= 40 && b.width >= 40, `${id} is too small: ` + JSON.stringify(b))
  }

  // Send sends.
  await page.getByTestId('send').tap()
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  assert.equal(await input.inputValue(), '')

  // A running task: Stop is thumb sized and stops it.
  await input.fill('/mogu-slow')
  await page.getByTestId('send').tap()
  await page.getByTestId('stop').waitFor({ timeout: 10000 })
  const stop = await box(page, 'stop')
  assert.ok(stop.height >= 40 && stop.width >= 40, 'stop is too small: ' + JSON.stringify(stop))
  shots.push(await shot(page, 'mobile-composer-busy'))
  await page.getByTestId('stop').tap()
  await page.getByTestId('stop').waitFor({ state: 'hidden', timeout: 10000 })

  // Soft keyboard open: the visible viewport shrinks to 420px.
  await page.setViewportSize({ width: 390, height: 420 })
  await page.evaluate(() => document.documentElement.style.setProperty('--mg-viewport-height', '420px'))
  await input.tap()
  await input.fill(Array.from({ length: 60 }, (_, i) => 'draft line ' + i).join('\n'))
  await page.waitForTimeout(100)
  const area = await box(page, 'composer-input')
  assert.ok(area.height <= 420 * 0.3 + 1, 'the draft grows past the visible viewport: ' + area.height)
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
  assert.equal(await input.getAttribute('placeholder'), '给 pi 发消息…  /  @')
  await input.tap()
  await input.fill('你好\n第二行')
  const layout = await page.evaluate(() => {
    const r = (id) => document.querySelector(`[data-testid="${id}"]`)?.getBoundingClientRect().toJSON()
    return { overflow: document.documentElement.scrollWidth - innerWidth, send: r('send'), model: r('model-button'), attach: r('attach'), box: r('composer-box') }
  })
  assert.ok(layout.overflow <= 0, 'sideways scroll: ' + JSON.stringify(layout))
  for (const k of ['send', 'model', 'attach']) assert.ok(layout[k].right <= 320 && layout[k].left >= 0 && layout[k].height >= 40, k + ': ' + JSON.stringify(layout))
  const shotPath = await shot(page, 'mobile-composer-320-zh')
  await page.getByTestId('send').tap()
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  assert.deepEqual(errors, [])
  console.log('screenshots', shotPath)
  await context.close()
})

test('landscape touch phone: Enter adds a line, Enter in completion inserts', { timeout: 60000 }, async () => {
  // Pair directly in landscape: the form must scroll to Pair, then the page enters the daemon.
  const { context, page, errors } = await phone(844, 'en-US', 390)
  const input = page.getByTestId('composer-input')
  assert.equal(await page.getByTestId('send').getAttribute('title'), 'Send')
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

test('desktop keeps Enter to send', { timeout: 60000 }, async () => {
  const { context, page, errors } = await open(browser, server.base, { width: 1440, height: 900 })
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
