// The shell and the shared layout: the top bar (sidebar toggle, working
// directory, session menu, connection status), the conversation width
// (/width 760|900|1200), Markdown typography and overflow, and resizing the
// sidebar and details panes (drag, double click, keys).
//
// The Markdown sample is added to the snapshots the page receives (a
// WebSocket route in the browser), since the fake Pi only answers with a
// fixed line; nothing is changed in the daemon or its files.
// Run with: bash scripts/e2e.sh e2e/shell.spec.mjs
import { after, before, test } from 'node:test'
import assert from 'node:assert/strict'
import { env, launch, open, send, serve, shot } from './helpers.mjs'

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

async function until(fn, ms = 4000, what = 'condition') {
  const end = Date.now() + ms
  for (;;) {
    const v = await fn()
    if (v) return v
    if (Date.now() > end) throw new Error('timed out waiting for ' + what)
    await new Promise((r) => setTimeout(r, 50))
  }
}

const LONG_PATH = '/home/someone/projects/a-rather-long-project-name/packages/frontend/src/features/conversation/components/VeryLongComponentNameThatKeepsGoing.vue'
const SAMPLE = [
  '# Release notes',
  '',
  'The daemon now **keeps** sessions alive while they run. 中文与 English 混排时，行距保持舒适，标点不挤。',
  '',
  '## Changes',
  '',
  '- First point with `inline code`',
  '- Second point',
  '  - nested one',
  '  - nested two',
  '- [ ] a task to do',
  '- [x] a task done',
  '',
  '1. one',
  '2. two',
  '',
  '> A quote that explains why.',
  '',
  '### Files',
  '',
  'Changed: ' + LONG_PATH,
  '',
  'URL: https://example.com/' + 'a'.repeat(160),
  '',
  '| Name | Path | Lines | Notes |',
  '| --- | --- | --- | --- |',
  '| sessions | ' + LONG_PATH + ' | 1200 | the longest cell in the table, which keeps going so the table is wider than the column |',
  '| ui | src/stores/ui.ts | 260 | short |',
  '',
  '| a | b | c | d | e | f | g |',
  '| --- | --- | --- | --- | --- | --- | --- |',
  '| one | two | three | four | five | six | seven |',
  '',
  '```ts',
  'export function veryLongFunctionName(parameterOne: string, parameterTwo: number, parameterThree: boolean): Promise<void> { return run(parameterOne, parameterTwo) }',
  'const x = 1',
  '```',
  '',
  '---',
  '',
  'MD_SAMPLE_END',
].join('\n')

/** A page whose first user turn also shows the Markdown sample (after a reload). */
async function sample(viewport = { width: 1440, height: 900 }, colorScheme = 'light') {
  const { context, page, errors } = await open(browser, server.base, viewport, { colorScheme })
  let armed = false
  await context.routeWebSocket(/\/ws/, (ws) => {
    const upstream = ws.connectToServer()
    ws.onMessage((m) => upstream.send(m))
    upstream.onMessage((m) => {
      try {
        const f = JSON.parse(String(m))
        const snap = f.result && typeof f.result === 'object' && Array.isArray(f.result.items) && 'revision' in f.result ? f.result : null
        if (armed && snap && !snap.meta?.busy && snap.items.some((i) => i.role === 'user')) {
          snap.items.push({ id: 'md-user', role: 'user', text: 'MD_SAMPLE' }, { id: 'md-sample', role: 'assistant', text: SAMPLE, messageIndex: 990 })
          return ws.send(JSON.stringify(f))
        }
      } catch {}
      ws.send(m)
    })
  })
  await send(page, 'hi shell')
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  await page.waitForTimeout(400)
  armed = true
  await page.reload()
  await page.getByTestId('composer-input').waitFor({ timeout: 15000 })
  if (viewport.width < 768) {
    await page.getByTestId('show-sidebar').click()
    await page.waitForTimeout(350)
  }
  await page.getByTestId('history-row').first().getByTestId('session-entry').click()
  await page.getByText('MD_SAMPLE_END').first().waitFor({ timeout: 15000 })
  if (viewport.width < 768) {
    // Picking a session closes the drawer; let it slide away.
    if (await page.getByTestId('hide-sidebar').count()) await page.getByTestId('hide-sidebar').click()
    await page.waitForTimeout(450)
  }
  return { context, page, errors }
}

/** Edges of the message column's content box and of the composer column. */
async function columns(page) {
  return page.evaluate(() => {
    const box = (sel) => {
      const el = document.querySelector(sel)
      if (!el) return null
      const r = el.getBoundingClientRect()
      const s = getComputedStyle(el)
      return { left: r.left, right: r.right, text: r.width - parseFloat(s.paddingLeft) - parseFloat(s.paddingRight) }
    }
    return { messages: box('[data-testid="transcript-column"]'), composer: box('[data-testid="composer-column"]') }
  })
}

function aligned(c, what) {
  assert.ok(c.messages && c.composer, what + ': missing column ' + JSON.stringify(c))
  assert.ok(Math.abs(c.messages.left - c.composer.left) <= 1 && Math.abs(c.messages.right - c.composer.right) <= 1, what + ': edges differ ' + JSON.stringify(c))
}

const pageOverflow = (page) => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)

test('conversation width: 900 by default, /width 760 and 1200, aligned with the composer', async () => {
  const { context, page, errors } = await sample()
  const shots = []
  let c = await columns(page)
  aligned(c, '900')
  assert.ok(Math.abs(c.messages.text - 900) <= 1, 'default text width ' + c.messages.text)
  shots.push(await shot(page, 'shell-width-900'))
  // 760: exactly; 1200: as wide as the main column allows (it is narrower
  // than 1200 + padding at 1440 with the sidebar), never wider than 1200.
  await send(page, '/width 760')
  await until(async () => Math.abs((await columns(page)).messages.text - 760) <= 1, 4000, 'width 760')
  aligned(await columns(page), '760')
  shots.push(await shot(page, 'shell-width-760'))
  await send(page, '/width 1200')
  await until(async () => (await columns(page)).messages.text > 1000, 4000, 'width 1200')
  c = await columns(page)
  assert.ok(c.messages.text <= 1200, 'wider than 1200: ' + c.messages.text)
  aligned(c, '1200')
  shots.push(await shot(page, 'shell-width-1200'))
  assert.equal(await page.evaluate(() => localStorage.getItem('mogu.web.v1:pref:columnWidth')), '1200')
  // Saved: a reload keeps 1200.
  await page.reload()
  await page.getByTestId('composer-input').waitFor()
  await page.getByTestId('history-row').first().getByTestId('session-entry').click()
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  assert.equal(await page.evaluate(() => getComputedStyle(document.documentElement).getPropertyValue('--mg-column').trim()), '1200px')

  // The settings row switches it too, at once.
  await page.getByTestId('open-settings').click()
  const row = page.getByTestId('setting-width')
  await row.getByRole('radio', { name: '900' }).click()
  assert.equal(await page.evaluate(() => localStorage.getItem('mogu.web.v1:pref:columnWidth')), '900')
  shots.push(await shot(page, 'shell-settings-width'))
  await page.keyboard.press('Escape')

  // A narrow window: no sideways scrolling, still aligned.
  await page.setViewportSize({ width: 900, height: 900 })
  await page.waitForTimeout(200)
  aligned(await columns(page), 'tablet')
  assert.ok((await pageOverflow(page)) <= 0, 'page scrolls sideways at 900')
  shots.push(await shot(page, 'shell-tablet'))
  assert.deepEqual(errors, [])
  console.log('# screenshots', shots.join(' '))
  await context.close()
})

test('Markdown: 15px / 1.7 reading text, wrapping paths, scrolling code and tables', async () => {
  const shots = []
  for (const [name, viewport, scheme] of [
    ['desktop-light', { width: 1440, height: 900 }, 'light'],
    ['desktop-dark', { width: 1440, height: 900 }, 'dark'],
    ['phone-light', { width: 390, height: 844 }, 'light'],
    ['phone-dark', { width: 390, height: 844 }, 'dark'],
  ]) {
    const { context, page, errors } = await sample(viewport, scheme)
    const md = page.locator('[data-testid="markdown"]', { hasText: 'MD_SAMPLE_END' }).first()
    const m = await md.evaluate((el) => {
      const p = el.querySelector('p')
      const s = getComputedStyle(p)
      const pre = el.querySelector('pre')
      const table = el.querySelector('table')
      const col = el.closest('[data-testid="transcript-column"]')
      return {
        size: s.fontSize,
        line: parseFloat(s.lineHeight) / parseFloat(s.fontSize),
        preScrolls: pre.scrollWidth > pre.clientWidth + 4 && getComputedStyle(pre).overflowX === 'auto',
        preFont: getComputedStyle(pre).fontSize,
        tableScrolls: [...el.querySelectorAll('table')].some((t) => t.scrollWidth > t.clientWidth + 4 && getComputedStyle(t).overflowX === 'auto'),
        narrowestCell: Math.min(...[...table.querySelectorAll('th')].map((c) => c.getBoundingClientRect().width)) / parseFloat(getComputedStyle(table).fontSize),
        mdOverflow: el.scrollWidth - el.clientWidth,
        colOverflow: col.scrollWidth - col.clientWidth,
        tasks: el.querySelectorAll('.md-task').length,
        done: el.querySelectorAll('.md-task-done').length,
      }
    })
    assert.equal(m.size, '15px', name)
    assert.ok(Math.abs(m.line - 1.7) < 0.02, name + ' line height ' + m.line)
    assert.equal(m.preFont, '13px', name)
    assert.ok(m.preScrolls, name + ': the code block does not scroll inside itself')
    // No column is squeezed to a word per line: a table that does not fit
    // (on a phone) scrolls inside itself instead.
    assert.ok(m.narrowestCell >= 5.9, name + ': a squeezed table column ' + m.narrowestCell)
    if (name.startsWith('phone')) assert.ok(m.tableScrolls, name + ': the wide table does not scroll inside itself')
    assert.ok(m.mdOverflow <= 1 && m.colOverflow <= 1, name + ': the text widens the column ' + JSON.stringify(m))
    assert.deepEqual([m.tasks, m.done], [2, 1], name + ': task markers')
    assert.ok((await pageOverflow(page)) <= 0, name + ': page scrolls sideways')
    await md.locator('h1').scrollIntoViewIfNeeded()
    shots.push(await shot(page, 'shell-markdown-' + name))
    await md.locator('table').first().scrollIntoViewIfNeeded()
    shots.push(await shot(page, 'shell-markdown-' + name + '-table'))
    assert.deepEqual(errors, [])
    await context.close()
  }
  console.log('# screenshots', shots.join(' '))
})

test('top bar: sidebar toggle, working directory, session menu, connection status', async () => {
  const { context, page, errors } = await open(browser, server.base)
  const shots = []
  await send(page, 'hi header')
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  const header = page.getByTestId('main-header')
  // The header and the sidebar's project head are one line.
  const heights = await page.evaluate(() => [document.querySelector('[data-testid="main-header"]').getBoundingClientRect().height, document.querySelector('[data-testid="project-button"],[data-testid="project-setup"]').parentElement.getBoundingClientRect().height])
  assert.equal(heights[0], heights[1], 'header and project head heights ' + heights)

  // Working directory: the project's folder, full path on hover.
  const cwd = header.getByTestId('header-cwd')
  assert.match(await cwd.innerText(), /proj$/)
  assert.match(await cwd.getAttribute('title'), /\/proj$/)

  // Connection status: says what it means, never the token.
  const status = header.getByTestId('connection-status')
  const title = await status.getAttribute('title')
  assert.match(title, /^Connected to .*127\.0\.0\.1:\d+.*mogud/)
  assert.ok(!title.includes(env.token))
  assert.equal(await header.getByTestId('connection-dot').getAttribute('data-state'), 'open')

  // The session menu runs existing commands only.
  await header.getByTestId('header-menu').click()
  const menu = page.getByRole('menu')
  await menu.waitFor()
  const ids = await menu.locator('[role="menuitem"]').evaluateAll((els) => els.map((e) => e.dataset.testid))
  for (const id of ['rename', 'fork', 'copy-cwd', 'copy-file', 'close', 'delete']) assert.ok(ids.includes('header-menu-' + id), 'menu lacks ' + id + ': ' + ids)
  const red = await menu.locator('[role="menuitem"]').evaluateAll((els) => els.filter((e) => /danger/.test(e.className)).length)
  assert.equal(red, 0, 'a red entry')
  shots.push(await shot(page, 'shell-header-menu'))
  await page.keyboard.press('Escape')
  await menu.waitFor({ state: 'hidden' })
  await header.getByTestId('header-menu').click()
  await page.getByTestId('header-menu-rename').click()
  await page.getByRole('dialog').waitFor()
  await page.keyboard.press('Escape')

  // Sidebar toggle: hide, then show again (saved).
  await header.getByTestId('hide-sidebar').click()
  await page.getByTestId('sidebar').waitFor({ state: 'detached' })
  assert.equal(await page.evaluate(() => localStorage.getItem('mogu.web.v1:pref:sidebarHidden')), 'true')
  shots.push(await shot(page, 'shell-sidebar-hidden'))
  await header.getByTestId('show-sidebar').click()
  await page.getByTestId('sidebar').waitFor()

  // The dot opens the daemon switcher.
  await status.click()
  await page.getByTestId('daemon-panel').waitFor()
  await page.keyboard.press('Escape')

  // Dark theme and a phone: the bar fits.
  await page.emulateMedia({ colorScheme: 'dark' })
  shots.push(await shot(page, 'shell-header-dark'))
  await page.setViewportSize({ width: 390, height: 844 })
  await page.waitForTimeout(200)
  const fit = await header.evaluate((h) => h.scrollWidth - h.clientWidth)
  assert.ok(fit <= 0, 'header overflows on a phone')
  assert.ok((await pageOverflow(page)) <= 0)
  shots.push(await shot(page, 'shell-header-phone'))
  await header.getByTestId('show-sidebar').click()
  await page.getByTestId('sidebar').waitFor()
  await page.waitForTimeout(350)
  shots.push(await shot(page, 'shell-phone-drawer'))
  assert.deepEqual(errors, [])
  console.log('# screenshots', shots.join(' '))
  await context.close()
})

test('panes: drag to resize, double-click to reset, keys', async () => {
  const { context, page, errors } = await open(browser, server.base)
  const shots = []
  const sidebarWidth = () => page.evaluate(() => document.querySelector('[data-testid="sidebar"]').closest('aside').getBoundingClientRect().width)
  const handle = page.locator('[data-testid="pane-resizer"][data-pane="sidebar"]')
  assert.equal(Math.round(await sidebarWidth()), 288)
  const box = await handle.boundingBox()
  const x = box.x + box.width / 2
  const y = 400
  await page.mouse.move(x, y)
  await page.mouse.down()
  await page.mouse.move(x + 40, y, { steps: 4 })
  await page.mouse.move(x + 80, y, { steps: 4 })
  assert.equal(await handle.getAttribute('data-dragging'), 'true')
  // No text gets selected while dragging.
  assert.equal(await page.evaluate(() => document.body.style.userSelect), 'none')
  shots.push(await shot(page, 'shell-resize-dragging'))
  await page.mouse.up()
  assert.equal(Math.round(await sidebarWidth()), 368)
  assert.equal(await page.evaluate(() => localStorage.getItem('mogu.web.v1:pref:sidebarWidth')), '368')
  assert.equal(await page.evaluate(() => document.body.style.userSelect), '')
  // Double click: back to the default.
  const box2 = await handle.boundingBox()
  await page.mouse.dblclick(box2.x + box2.width / 2, y)
  await until(async () => Math.round(await sidebarWidth()) === 288, 2000, 'reset to 288')
  // Keys: focus, → widens by 16, Enter resets.
  await handle.focus()
  await page.keyboard.press('ArrowRight')
  assert.equal(Math.round(await sidebarWidth()), 304)
  await page.keyboard.press('Shift+ArrowLeft')
  assert.equal(Math.round(await sidebarWidth()), 240)
  await page.keyboard.press('Enter')
  assert.equal(Math.round(await sidebarWidth()), 288)

  // The details pane: drag wider, double-click back to 440.
  await send(page, 'hi panes')
  await page.getByText('Fixture prompt completed').first().waitFor({ timeout: 15000 })
  const transcript = page.getByTestId('transcript')
  const group = transcript.getByTestId('tool-group-toggle').first()
  if ((await group.getAttribute('aria-expanded')) !== 'true') await group.click()
  await transcript.getByTestId('tool-view').first().click()
  const pane = page.locator('[data-testid="pane-resizer"][data-pane="inspector"]')
  await pane.waitFor({ state: 'attached' })
  const inspectorWidth = () => page.evaluate(() => document.querySelector('[data-testid="pane-resizer"][data-pane="inspector"]').nextElementSibling.getBoundingClientRect().width)
  assert.equal(Math.round(await inspectorWidth()), 440)
  const pb = await pane.boundingBox()
  await page.mouse.move(pb.x + pb.width / 2, y)
  await page.mouse.down()
  await page.mouse.move(pb.x + pb.width / 2 - 60, y, { steps: 6 })
  await page.mouse.up()
  assert.equal(Math.round(await inspectorWidth()), 500)
  shots.push(await shot(page, 'shell-resize-details'))
  const pb2 = await pane.boundingBox()
  await page.mouse.dblclick(pb2.x + pb2.width / 2, y)
  await until(async () => Math.round(await inspectorWidth()) === 440, 2000, 'details reset')
  assert.deepEqual(errors, [])
  console.log('# screenshots', shots.join(' '))
  await context.close()
})
