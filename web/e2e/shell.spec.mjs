// The shell and the shared layout: the top bar (sidebar toggle, working
// directory, session menu, connection status), the conversation width
// (760, 900 or 1200 in Settings), Markdown typography and overflow, and resizing the
// sidebar and details panes (drag, double click, keys).
//
// The Markdown sample is added to the snapshots the page receives (a
// decrypted RPC fixture in the browser), since the fake Pi only answers with a
// fixed line; nothing is changed in the daemon or its files.
// Run with: bash scripts/e2e.sh e2e/shell.spec.mjs
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { afterLayout, assertColumnsAligned, browserFixture, contentColumns, env, pickWidth, sendSettled, shot, poll, waitForDrawer, waitForPalette } from './helpers.mjs'

const site = browserFixture()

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
  let armed = false
  const { context, page, errors } = await site.open(viewport, {
    colorScheme,
    routeRPC: () => ({
      response(f) {
        const snap = f.result
        if (armed && Array.isArray(snap?.items) && 'revision' in snap && !snap.meta?.busy && snap.items.some(i => i.role === 'user')) {
          snap.items.push({ id: 'md-user', role: 'user', text: 'MD_SAMPLE' }, { id: 'md-sample', role: 'assistant', text: SAMPLE, messageIndex: 990 })
          return f
        }
      },
    }),
  })
  await sendSettled(page, 'hi shell')
  await page.getByTestId('stop').waitFor({ state: 'hidden' })
  // The phone sidebar stays mounted while hidden. Match by file, not recency.
  const current = page.locator('[data-testid="active-entry"][aria-current="page"][title$=".jsonl"]')
  const file = await current.getAttribute('title')
  const entry = page.getByTestId('history-row').locator(`[data-testid="session-entry"][title="${file}"]`)
  await entry.waitFor({ state: 'attached' })
  armed = true
  await page.reload()
  await page.getByTestId('composer-input').waitFor({ timeout: 15000 })
  if (viewport.width < 768) await page.getByTestId('show-sidebar').click()
  await entry.click()
  await current.and(page.locator(`[title="${file}"]`)).waitFor({ state: 'attached' })
  await page.getByText('MD_SAMPLE_END').first().waitFor({ timeout: 15000 })
  if (viewport.width < 768) {
    // Visibility transitions with the slide, so aria-hidden alone is too early.
    await page.locator('aside[aria-hidden="true"]').waitFor({ state: 'attached' })
    await page.getByTestId('sidebar-list').waitFor({ state: 'hidden' })
  }
  return { context, page, errors }
}

const pageOverflow = (page) => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)

test('conversation width: 900 by default, 760 and 1200 from Settings, aligned with the composer', async () => {
  const { context, page, errors } = await sample()
  const shots = []
  let c = await contentColumns(page)
  assertColumnsAligned(c, '900')
  assert.ok(Math.abs(c.messages.text - 900) <= 1, 'default text width ' + c.messages.text)
  shots.push(await shot(page, 'shell-width-900'))
  // 760: exactly; 1200: as wide as the main column allows (it is narrower
  // than 1200 + padding at 1440 with the sidebar), never wider than 1200.
  await pickWidth(page, 760)
  await poll(async () => Math.abs((await contentColumns(page)).messages.text - 760) <= 1, 4000, 'timed out waiting for width 760')
  assertColumnsAligned(await contentColumns(page), '760')
  shots.push(await shot(page, 'shell-width-760'))
  await pickWidth(page, 1200)
  await poll(async () => (await contentColumns(page)).messages.text > 1000, 4000, 'timed out waiting for width 1200')
  c = await contentColumns(page)
  assert.ok(c.messages.text <= 1200, 'wider than 1200: ' + c.messages.text)
  assertColumnsAligned(c, '1200')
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
  await afterLayout(page)
  assertColumnsAligned(await contentColumns(page), 'tablet')
  assert.ok((await pageOverflow(page)) <= 0, 'page scrolls sideways at 900')
  shots.push(await shot(page, 'shell-tablet'))
  assert.deepEqual(errors, [])
  console.log('# screenshots', shots.join(' '))
  await context.close()
})

test('Markdown: 15px / 1.7 reading text, wrapping paths, scrolling code and tables', async () => {
  const shots = []
  const { context, page, errors } = await sample({ width: 1440, height: 900 }, 'light')
  try {
    const checkMarkdown = async (name, phone) => {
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
      await page.mouse.move(0, 0)
      const copy = md.getByTestId('code-copy').first()
      await copy.scrollIntoViewIfNeeded()
      const toolbar = await copy.evaluate(button => {
        const pre = button.closest('pre')
        const bounds = pre.getBoundingClientRect()
        const code = pre.querySelector('code').getBoundingClientRect()
        const label = pre.querySelector('[data-code-bar] > span')
        const lang = label.getBoundingClientRect()
        const first = button.getBoundingClientRect()
        pre.scrollLeft = pre.scrollWidth
        const last = button.getBoundingClientRect()
        const shifted = label.getBoundingClientRect()
        pre.scrollLeft = 0
        const visible = el => el.checkVisibility({ opacityProperty: true, visibilityProperty: true })
        return {
          fits: visible(button) && first.left >= bounds.left + bounds.width / 2 && first.right <= bounds.right &&
            first.bottom <= code.top && lang.right <= first.left && lang.bottom <= code.top,
          aligned: visible(label) && Math.abs(lang.left - code.left) < 1 &&
            Math.abs(lang.y + lang.height / 2 - first.y - first.height / 2) < 1,
          pinned: Math.abs(first.x - last.x) < 1 && Math.abs(lang.x - shifted.x) < 1,
        }
      })
      assert.ok(toolbar.fits, name + ': Copy stays visible above long code without hover or focus')
      assert.ok(toolbar.aligned, name + ': language lines up with the code and the center of Copy')
      assert.ok(toolbar.pinned, name + ': scrolling code keeps the language and Copy in place')
      assert.ok(m.narrowestCell >= 5.9, name + ': a squeezed table column ' + m.narrowestCell)
      if (phone) assert.ok(m.tableScrolls, name + ': the wide table does not scroll inside itself')
      assert.ok(m.mdOverflow <= 1 && m.colOverflow <= 1, name + ': the text widens the column ' + JSON.stringify(m))
      assert.deepEqual([m.tasks, m.done], [2, 1], name + ': task markers')
      assert.ok((await pageOverflow(page)) <= 0, name + ': page scrolls sideways')
      const glass = await page.getByTestId('main-header').evaluate(header => {
        const fade = getComputedStyle(header, '::before')
        const transcript = document.querySelector('[data-testid="transcript"]')
        return {
          border: getComputedStyle(header).borderBottomWidth,
          mask: fade.maskImage, blur: fade.backdropFilter,
          overlap: header.getBoundingClientRect().bottom - transcript.getBoundingClientRect().top,
          inset: parseFloat(getComputedStyle(transcript).scrollPaddingTop),
        }
      })
      assert.equal(glass.border, '0px')
      assert.match(glass.mask, /linear-gradient/)
      assert.match(glass.blur, /blur\(16px\)/)
      assert.equal(glass.overlap, phone ? 56 : 60)
      assert.equal(glass.inset, glass.overlap)
      if (env.shots) {
        await md.locator('h1').scrollIntoViewIfNeeded()
        shots.push(await shot(page, 'shell-markdown-' + name))
        await md.locator('table').first().scrollIntoViewIfNeeded()
        shots.push(await shot(page, 'shell-markdown-' + name + '-table'))
      }
    }
    await checkMarkdown('desktop-light', false)
    if (env.shots) {
      await page.emulateMedia({ colorScheme: 'dark' })
      await waitForPalette(page, 'dark')
      await afterLayout(page)
      await checkMarkdown('desktop-dark', false)
      await page.emulateMedia({ colorScheme: 'light' })
      await waitForPalette(page, 'light')
    }
    await page.setViewportSize({ width: 390, height: 844 })
    await page.getByTestId('show-sidebar').waitFor()
    await afterLayout(page)
    await checkMarkdown('phone-light', true)
    if (env.shots) {
      await page.emulateMedia({ colorScheme: 'dark' })
      await waitForPalette(page, 'dark')
      await afterLayout(page)
      await checkMarkdown('phone-dark', true)
    }
    assert.deepEqual(errors, [])
  } finally { await context.close() }
  console.log('# screenshots', shots.join(' '))
})

test('top bar: sidebar toggle, working directory, session menu, connection status', async () => {
  const { context, page, errors } = await site.open()
  const shots = []
  await sendSettled(page, 'hi header')
  const header = page.getByTestId('main-header')
  // The sidebar has its own two-line project header.
  const heights = await page.evaluate(() => [document.querySelector('[data-testid="main-header"]').getBoundingClientRect().height, document.querySelector('[data-testid="project-button"],[data-testid="project-setup"]').parentElement.getBoundingClientRect().height])
  assert.deepEqual(heights, [60, 60], 'conversation and project headers share a height')
  const centers = await page.evaluate(() => [
    '[data-testid="project-button"] svg, [data-testid="project-setup"] svg',
    '[data-testid="project-header-path"]',
    '[data-testid="open-resume"] svg',
    '[data-testid="hide-sidebar"] svg',
  ].map(selector => {
    const el = document.querySelector(selector)
    const box = (el.matches('[data-testid="project-header-path"]') ? el.parentElement : el).getBoundingClientRect()
    return box.top + box.height / 2
  }))
  assert.ok(centers.every(y => y === centers[0]), 'header centers: ' + centers)

  // Working directory: the project's folder, full path on hover.
  const cwd = header.getByTestId('header-cwd')
  assert.match(await cwd.innerText(), /proj$/)
  assert.match(await cwd.getAttribute('title'), /\/proj$/)

  // Connection status: says what it means, never the token.
  const title = await header.getAttribute('aria-description')
  assert.match(title, /^Connected to .*127\.0\.0\.1:\d+.*mogud/)
  assert.ok(!title.includes(env.token))
  assert.equal(await header.getAttribute('data-state'), 'open')
  assert.equal(await header.getByTestId('connection-dot').count(), 0)

  // The title and directory share the only desktop session trigger.
  const trigger = header.getByTestId('header-menu')
  assert.equal(await trigger.count(), 1)
  // A nested worktree path can be much wider than the session title.
  await cwd.locator('bdi').evaluate(el => { el.textContent = '~/workspace/mogu-worktrees/fix-web/proj' })
  const [toggle, button, name, path, arrow] = await Promise.all([
    header.getByTestId('hide-sidebar'), trigger, trigger.getByTestId('tab-title'),
    trigger.getByTestId('header-cwd'), trigger.locator('svg'),
  ].map(el => el.boundingBox()))
  assert.ok(button.x >= toggle.x + toggle.width, 'the title and sidebar button do not overlap')
  assert.ok(name.x - (toggle.x + toggle.width) <= 10, 'title sits close to the sidebar button')
  assert.ok(button.x <= name.x && name.x + name.width <= path.x && path.x + path.width <= arrow.x)
  assert.ok(arrow.x + arrow.width <= button.x + button.width)
  const trailing = button.x + button.width - (arrow.x + arrow.width)
  assert.ok(Math.abs(trailing - (name.x - button.x)) <= 1, `uneven session button padding: ${trailing}px right`)
  await cwd.click()
  const menu = page.getByRole('menu')
  await menu.waitFor()
  const ids = await menu.locator('[role="menuitem"]').evaluateAll((els) => els.map((e) => e.dataset.testid))
  for (const id of ['daemon', 'rename', 'fork', 'copy-cwd', 'copy-file', 'close', 'delete']) assert.ok(ids.includes('header-menu-' + id), 'menu lacks ' + id + ': ' + ids)
  const panel = await menu.locator('..').boundingBox()
  assert.ok(Math.abs(panel.x - button.x) <= 1 && panel.y >= button.y + button.height)
  assert.equal(await trigger.getAttribute('aria-expanded'), 'true')
  assert.deepEqual(await menu.locator('.text-danger').evaluateAll(els => els.map(el => el.dataset.testid)), ['header-menu-delete'])
  shots.push(await shot(page, 'shell-header-menu'))
  await page.keyboard.press('Escape')
  await menu.waitFor({ state: 'hidden' })
  assert.ok(await trigger.evaluate(el => el === document.activeElement))
  await trigger.press('Enter')
  await menu.waitFor()
  await page.keyboard.press('ArrowDown')
  assert.ok(await page.getByTestId('header-menu-rename').evaluate(el => el === document.activeElement))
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

  // The daemon switcher is in More instead of a separate status dot.
  await header.getByTestId('header-menu').click()
  await page.getByTestId('header-menu-daemon').click()
  await page.getByTestId('daemon-panel').waitFor()
  await page.keyboard.press('Escape')

  // Dark theme and a phone: the bar fits.
  if (env.shots) {
    await page.emulateMedia({ colorScheme: 'dark' })
    await waitForPalette(page, 'dark')
    shots.push(await shot(page, 'shell-header-dark'))
  }
  await page.setViewportSize({ width: 390, height: 844 })
  await header.getByTestId('show-sidebar').waitFor()
  await afterLayout(page)
  const fit = await header.evaluate((h) => h.scrollWidth - h.clientWidth)
  assert.ok(fit <= 0, 'header overflows on a phone')
  assert.ok((await pageOverflow(page)) <= 0)
  shots.push(await shot(page, 'shell-header-phone'))
  await header.getByTestId('show-sidebar').click()
  await page.getByTestId('sidebar').waitFor()
  await waitForDrawer(page, true)
  shots.push(await shot(page, 'shell-phone-drawer'))
  assert.deepEqual(errors, [])
  console.log('# screenshots', shots.join(' '))
  await context.close()
})

test('panes: drag to resize, double-click to reset, keys', async () => {
  const { context, page, errors } = await site.open()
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
  await poll(async () => Math.round(await sidebarWidth()) === 288, 2000, 'timed out waiting for reset to 288')
  // Keys: focus, → widens by 16, Enter resets.
  await handle.focus()
  await page.keyboard.press('ArrowRight')
  assert.equal(Math.round(await sidebarWidth()), 304)
  await page.keyboard.press('Shift+ArrowLeft')
  assert.equal(Math.round(await sidebarWidth()), 240)
  await page.keyboard.press('Enter')
  assert.equal(Math.round(await sidebarWidth()), 288)

  // The details pane: drag wider, double-click back to 440.
  await sendSettled(page, 'hi panes')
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
  await poll(async () => Math.round(await inspectorWidth()) === 440, 2000, 'timed out waiting for details reset')
  assert.deepEqual(errors, [])
  console.log('# screenshots', shots.join(' '))
  await context.close()
})
