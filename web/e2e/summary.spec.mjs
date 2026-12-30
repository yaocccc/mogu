import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFile, unlink, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { afterLayout, browserFixture, installPlugins, RoutedWire, send, sendSettled, shot, Wire } from './helpers.mjs'

const site = browserFixture()
const summary = { id: 'updatePlan.plan', title: 'Plan' }

const marker = [{ text: '[loading]' }]
const timer = { startedAt: 1000, finishedAt: 753000 }
const title = 'Review the layout '.repeat(12).trim()
const meta = 'deep · executor'
const rows = [
  { marker, spans: [{ text: title }], meta: [{ text: meta, tone: 'dim' }], timer },
  { marker: [{ text: '◆' }], spans: [{ text: 'Checking' }], timer },
  { marker, spans: [{ text: 'Waiting' }], meta: [{ text: 'Long detail '.repeat(20) }] },
]

async function checkSummaryRows(panel) {
  const list = panel.getByRole('list').filter({ hasText: meta })
  const row = list.getByRole('listitem').first()
  const box = await row.boundingBox()
  const icon = await row.locator('[data-display-loading]').boundingBox()
  const label = row.getByText(title, { exact: true })
  const text = await label.boundingBox()
  const detail = row.getByText(meta, { exact: true })
  const elapsed = row.getByText('12m32s', { exact: true })
  const left = await detail.boundingBox()
  const right = await elapsed.boundingBox()
  assert.ok(Math.abs(text.y + text.height / 2 - icon.y - icon.height / 2) < 2, 'marker and long title share one line')
  assert.ok(await label.evaluate(el => {
    const clip = el.parentElement
    return clip.scrollWidth > clip.clientWidth && getComputedStyle(clip).textOverflow === 'ellipsis'
  }))
  assert.ok(left.y >= text.y + text.height && left.x === text.x && left.x > icon.x, 'metadata starts under the title')
  assert.ok(Math.abs(left.y + left.height / 2 - right.y - right.height / 2) < 2)
  assert.ok(left.x + left.width < right.x && Math.abs(right.x + right.width - box.x - box.width) < 1)
  assert.equal((await row.textContent()).split('·').length, 2, 'no separator before the timer')
  const color = el => getComputedStyle(el).color
  assert.equal(await label.evaluate(color), await panel.evaluate(color))
  assert.equal(await label.evaluate(el => getComputedStyle(el).fontWeight), '400')
  const dim = await detail.evaluate(color) // Explicit tone in the fixture.
  assert.notEqual(dim, await label.evaluate(color))
  assert.equal(await elapsed.evaluate(color), dim)
  const checking = await list.getByText('Checking').boundingBox()
  const alone = await list.getByRole('listitem').nth(1).getByText('12m32s').boundingBox()
  assert.ok(alone.y >= checking.y + checking.height && Math.abs(alone.x + alone.width - box.x - box.width) < 1)
  const extra = list.getByText(/Long detail/)
  const long = await extra.boundingBox()
  assert.ok(long.x === (await list.getByText('Waiting').boundingBox()).x && long.height === left.height, 'metadata alone stays aligned under its title')
  assert.equal(await extra.evaluate(color), dim)
}

// Keep the real session, subscription, transcript and header. Only the
// registration and summary are fixtures so we can force long content.
for (const phone of [false, true]) {
  test(`session Summary stays inside the ${phone ? 'phone' : 'desktop'} viewport`, { timeout: 30000 }, async t => {
    const reads = []
    let update = 'Initial'
    const long = { id: 'notes.review', title: 'LongTitle'.repeat(8) }
    const { page, context, errors } = await site.open(phone ? { width: 320, height: 640 } : undefined, {
      hasTouch: phone, isMobile: phone, locale: phone ? 'zh-CN' : 'en-US',
      routeRPC() {
        let info
        return {
          request(f) {
            if (f.method === 'daemon.info') info = f.id
            if (f.method !== 'session.summary') return
            reads.push(f.params)
            const blocks = [{ kind: 'list', rows }, { kind: 'text', text: `${update}\n` + 'Port the sidebar renderer\n'.repeat(100) }]
            const cards = [{ id: summary.id, title: summary.title, text: '', blocks }]
            if (phone) cards.push({ id: long.id, title: long.title, text: '', blocks: [{ kind: 'list', rows: [
              { marker: [{ text: '☐' }], spans: [{ text: 'LongTask'.repeat(10) }] },
            ] }] })
            return { id: f.id, result: { revision: 1, cards } }
          },
          response(f) {
            if (f.id !== info || !f.result) return
            f.result.pluginSummaries = [...(f.result.pluginSummaries ?? []), summary, ...(phone ? [long] : [])]
            return f
          },
        }
      },
    })
    t.after(() => context.close())
    page.setDefaultTimeout(8000)
    const header = page.getByTestId('main-header')
    const trigger = header.getByRole('button', { name: phone ? '摘要' : 'Summary', exact: true })
    const panel = page.getByTestId('summary-panel')
    await page.getByTestId('empty-session').waitFor()
    await trigger.waitFor()
    assert.equal(reads.length, 0)
    if (phone) {
      await page.getByTestId('composer-input').fill('/mogu-plan')
      await page.getByTestId('send').tap()
    } else await send(page, '/mogu-plan')
    await page.getByTestId('transcript').getByText('Plan ready', { exact: true }).waitFor()
    await trigger.waitFor()
    assert.equal(reads.length, 0)
    async function checkRightmost() {
      await trigger.waitFor()
      const title = await header.getByTestId('tab-title').boundingBox()
      const toggle = await header.getByTestId(phone ? 'show-sidebar' : 'hide-sidebar').boundingBox()
      const button = await trigger.boundingBox()
      assert.ok(title?.width > 0 && toggle?.width > 0 && button?.width > 0)
      const size = phone ? 44 : 36
      assert.deepEqual([button.width, button.height], [size, size])
      const icon = await trigger.locator('svg').boundingBox()
      const iconSize = phone ? 20 : 16
      assert.deepEqual([icon.width, icon.height], [iconSize, iconSize])
      const edge = { x: 1, y: size / 2 }
      assert.ok(button.x + edge.x < icon.x)
      const otherButtons = await header.getByRole('button').all()
      for (const other of otherButtons) {
        if (await other.evaluate(el => el.matches('[data-testid="session-summary"]') || el.closest('[data-testid="summary-panel"]') !== null)) continue
        const box = await other.boundingBox()
        assert.ok(box.x + box.width <= button.x)
      }
      assert.ok(toggle.x + toggle.width <= title.x)
      assert.ok(button.x >= title.x + title.width && button.x + button.width <= page.viewportSize().width)
      assert.ok(button.x >= toggle.x + toggle.width, `Summary starts at ${button.x}, sidebar toggle ends at ${toggle.x + toggle.width}`)
      const right = await header.evaluate(el => el.getBoundingClientRect().right - parseFloat(getComputedStyle(el).paddingRight))
      assert.ok(Math.abs(button.x + button.width - right) < 1)
      return edge
    }
    const transcript = page.getByTestId('transcript')
    const input = page.getByTestId('composer-input')
    const composer = page.getByTestId('under-transcript')
    const focused = el => el === document.activeElement
    const activate = locator => phone ? locator.tap() : locator.click()
    async function checkPanel() {
      // Measure after the layout change and its ResizeObserver callbacks.
      await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
      const button = await trigger.boundingBox()
      const bounds = await panel.boundingBox()
      const area = await transcript.boundingBox()
      const bottom = await composer.boundingBox()
      const { width, height } = page.viewportSize()
      const section = await panel.locator('section').first().boundingBox()
      const left = section.x - bounds.x
      const top = section.y - bounds.y + await panel.evaluate(el => el.scrollTop)
      assert.ok(left >= 12 && left <= 14 && Math.abs(top - left) <= 2, `Summary insets: ${left}, ${top}`)
      assert.ok(bounds && bounds.x >= area.x && bounds.x + bounds.width <= width && bounds.y + bounds.height <= height)
      assert.ok(phone ? bounds.width <= width - 48 : Math.abs(bounds.width - 320) <= 3, `Summary width: ${bounds.width}`)
      assert.ok(Math.abs(bounds.x + bounds.width - button.x - button.width) <= 2)
      const gap = bounds.y - button.y - button.height
      assert.ok(gap >= 0 && gap <= 10, `Summary gap: ${gap}`)
      assert.ok(bounds.height > 40 && bounds.y + bounds.height < bottom.y, `Summary bottom ${bounds.y + bounds.height}, composer ${bottom.y}`)
    }
    const edge = await checkRightmost()
    const before = await transcript.boundingBox()
    if (phone) await trigger.tap({ position: edge })
    else await trigger.press('Enter')
    await panel.getByRole('heading', { name: 'Plan', exact: true }).waitFor()
    assert.ok(await panel.evaluate(focused))
    assert.ok(reads[0].session && Number.isInteger(reads[0].bindingEpoch))
    assert.deepEqual(await transcript.boundingBox(), before)
    await checkPanel()
    await checkSummaryRows(panel)
    await page.keyboard.press('Escape')
    assert.ok(await panel.isVisible())
    await activate(input)
    assert.ok(await panel.isVisible())
    assert.ok(await input.evaluate(focused))
    if (!phone) await panel.hover()
    assert.equal(await header.getByTestId('summary-pin').count(), 0)
    assert.ok(await panel.evaluate(el => {
      el.scrollTop = el.scrollHeight
      return el.scrollTop > 0 && el.scrollWidth <= el.clientWidth
    }))
    if (phone) {
      for (const value of [long.title, 'LongTask'.repeat(10)]) {
        assert.ok(await panel.getByText(value, { exact: true }).evaluate(el => {
          const text = el.getBoundingClientRect()
          const row = el.closest('h3,li').getBoundingClientRect()
          return text.height > 44 && text.top >= row.top && text.bottom <= row.bottom
        }))
      }
    }
    // Outside presses, a menu's Escape and editing (including completion)
    // must leave the same panel open, without pulling focus back on refresh.
    const area = await transcript.boundingBox()
    if (phone) await page.touchscreen.tap(area.x + 12, area.y + 120)
    else await page.mouse.click(area.x + 12, area.y + 120)
    assert.ok(await panel.isVisible())
    async function checkDrawer() {
      await header.getByTestId('show-sidebar').tap()
      await header.getByTestId('hide-sidebar').waitFor()
      assert.ok(await panel.evaluate(el => {
        const r = el.getBoundingClientRect()
        return !el.contains(document.elementFromPoint(r.right - 10, r.top + 10))
      }))
      await page.keyboard.press('Escape')
      await header.getByTestId('show-sidebar').waitFor()
      assert.ok(await panel.isVisible())
    }
    if (phone) await checkDrawer()
    const menu = header.getByTestId('header-menu')
    await menu.click()
    await page.getByRole('menu').waitFor()
    await page.keyboard.press('Escape')
    await page.getByRole('menu').waitFor({ state: 'detached' })
    assert.ok(await menu.evaluate(focused))
    assert.ok(await panel.isVisible())
    if (phone) await input.tap()
    else await input.click()
    await input.fill('/')
    await page.getByTestId('completion').waitFor()
    await input.press('Escape')
    await page.getByTestId('completion').waitFor({ state: 'detached' })
    assert.ok(await panel.isVisible())
    if (phone) await page.setViewportSize({ width: 320, height: 420 })
    await input.fill('edit\n'.repeat(6) + 'continue')
    await checkPanel()
    update = 'Refreshed after edit'
    if (phone) await page.getByTestId('send').tap()
    else await input.press('Enter')
    await transcript.getByText('Fixture prompt completed', { exact: true }).waitFor()
    await panel.getByText(update).waitFor()
    assert.ok(await input.evaluate(focused))
    await checkPanel()
    await activate(trigger)
    await panel.waitFor({ state: 'detached' })
    assert.equal(await trigger.getAttribute('aria-expanded'), 'false')
    await trigger.press('Enter')
    await panel.waitFor()
    assert.ok(await panel.evaluate(focused))
    assert.equal(await panel.evaluate(el => getComputedStyle(el).outlineStyle), 'none', 'focusing Summary should not frame the whole panel')
    await page.keyboard.press('Shift+Tab')
    assert.ok(await trigger.evaluate(focused))
    await page.keyboard.press('Escape')
    assert.ok(await panel.isVisible())
    assert.ok(await trigger.evaluate(focused))
    await page.keyboard.press('Tab')
    assert.ok(await panel.evaluate(focused))
    await trigger.press('Space')
    await panel.waitFor({ state: 'detached' })
    assert.ok(await trigger.evaluate(focused))
    await trigger.press('Space')
    await panel.waitFor()
    await input.press('Escape')
    assert.ok(await panel.isVisible())
    assert.ok(await input.evaluate(focused))
    const fold = panel.getByRole('button', { name: /Plan/ })
    await activate(fold)
    assert.equal(await fold.getAttribute('aria-expanded'), 'false')
    await activate(trigger)
    await panel.waitFor({ state: 'detached' })
    assert.equal(await trigger.getAttribute('aria-expanded'), 'false')
    await activate(trigger)
    assert.ok(await panel.isVisible())
    assert.equal(await fold.getAttribute('aria-expanded'), 'false')
    if (!phone) {
      const file = await page.locator('[data-testid="active-entry"][data-active="true"][title$=".jsonl"]').getAttribute('title')
      await page.getByTestId('new-session').click()
      await panel.waitFor({ state: 'detached' })
      await send(page, 'Another session')
      await transcript.getByText('Fixture prompt completed', { exact: true }).waitFor()
      assert.ok(reads.every(read => read.session === reads[0].session), 'the second session starts with its summary closed')
      await trigger.click()
      assert.equal(await fold.getAttribute('aria-expanded'), 'true')
      await page.locator(`[data-testid="active-entry"][title="${file}"]`).click()
      await panel.getByRole('heading', { name: 'Plan', exact: true }).waitFor()
      assert.equal(await fold.getAttribute('aria-expanded'), 'false')
    }
    const beforeReload = reads.length
    await page.evaluate(() => {
      localStorage.setItem('mogu.web.v1:pref:sidebarSide', '"right"') // obsolete preference
      localStorage.setItem('mogu.web.v1:pref:summaryPinned', 'true') // obsolete preference
    })
    await page.reload()
    await transcript.getByText('Plan ready', { exact: true }).waitFor()
    await checkRightmost()
    assert.equal(await trigger.getAttribute('aria-expanded'), 'false')
    assert.equal(await panel.count(), 0)
    assert.equal(reads.length, beforeReload)
    await activate(trigger)
    await panel.getByRole('heading', { name: 'Plan', exact: true }).waitFor()
    assert.equal(await fold.getAttribute('aria-expanded'), 'true')
    await panel.getByText(update).waitFor()
    await checkPanel()
    if (phone) await checkDrawer()
    else {
      await header.getByTestId('hide-sidebar').click()
      await header.getByTestId('show-sidebar').waitFor()
      await checkPanel()
    }
    await page.keyboard.press('Escape')
    assert.ok(await panel.isVisible())
    await activate(menu)
    await page.getByRole('menu').waitFor()
    assert.ok(await panel.isVisible())
    await page.keyboard.press('Escape')
    await page.getByRole('menu').waitFor({ state: 'detached' })
    await activate(trigger)
    await panel.waitFor({ state: 'detached' })
    assert.deepEqual(errors, [])
  })
}

test('built-in subtasks open real sessions on desktop and phone without summary plugins', { timeout: 45000 }, async t => {
  // Only the delegation links and status are synthetic. Create native histories
  // on the sandbox backend so open, restore, send and return exercise the real RPCs.
  const wire = new RoutedWire()
  await wire.connect()
  t.after(() => wire.close())
  const { defaultCwd: cwd } = await wire.call('daemon.info', {})
  const { routes } = await wire.call('models.preview', { cwd })
  const { routeId } = routes.find(route => route.available)
  const names = ['移动端结账体验优化', '核对订单金额', '确认支付流程', '优化地址选择', '检查优惠券规则', '回归测试']
  const sessions = []
  for (const name of names) {
    const { session } = await wire.call('session.new', { cwd, routeId })
    wire.target = { session: session.session, routeId }
    await wire.submit(name)
    await wire.call('sessions.rename', { logicalId: session.logicalId, name })
    sessions.push({ ...session, indexName: name, nativeName: '', title: name })
  }
  const [parent, ...children] = sessions
  const tasks = children.map((child, i) => ({ ...child, delegatedBy: parent.logicalId,
    lastDispatch: ['completed', undefined, 'completed', 'failed', undefined][i] }))
  const live = tasks.map((task, i) => ({ ...task, phase: 'live', status: ['working', 'waiting', 'idle', 'idle', 'working'][i] }))
  for (const phone of [false, true]) {
    const viewport = phone ? { width: 360, height: 760 } : { width: 1040, height: 680 }
    const reads = []
    const { page, context, errors } = await site.open(viewport, {
      locale: 'zh-CN', isMobile: phone, hasTouch: phone, prefs: { enterNewline: false },
      routeRPC: () => ({
        request({ id, method, params }) {
          if (method === 'sessions.live') return { id, result: { sessions: live } }
          if (method === 'sessions.list' && params.delegatedBy === parent.logicalId) return { id, result: { sessions: tasks } }
          if (method === 'session.subscribe' && children.some(s => s.session === params.session)) reads.push(params.session)
        },
        response(f) {
          if (f.event === 'sessions.live') return { ...f, data: { sessions: live } }
        },
      }),
    })
    t.after(() => context.close())
    page.setDefaultTimeout(8000)
    const press = el => phone ? el.tap() : el.click()
    if (phone) await press(page.getByTestId('show-sidebar'))
    await press(page.getByTestId('sidebar').getByText(parent.title, { exact: true }))
    if (!phone) await page.getByTestId('hide-sidebar').click()
    const input = page.getByTestId('composer-input')
    await input.fill('请汇总各项检查结果。')
    const trigger = page.getByTestId('session-summary')
    const panel = page.getByTestId('summary-panel')
    await press(trigger)
    await panel.getByText('失败', { exact: true }).waitFor()
    assert.equal(await panel.getByTestId('subtask').count(), 5)
    assert.equal(await panel.getByText('运行中', { exact: true }).count(), 2)
    assert.ok(await panel.getByText('待应答').isVisible())
    assert.ok(await panel.getByText('已完成').isVisible())
    assert.deepEqual(reads, [])
    await afterLayout(page)
    assert.ok(await panel.evaluate(el => el.scrollWidth === el.clientWidth && el.getBoundingClientRect().right <= innerWidth))
    await press(input)
    assert.ok(await panel.isVisible())
    assert.equal(await page.getByTestId('summary-pin').count(), 0)
    await shot(page, phone ? 'subtasks-phone' : 'subtasks-desktop')
    await press(panel.getByText(tasks[2].title, { exact: true }))
    await page.getByTestId('back-to-parent').waitFor()
    await sendSettled(page, '请再检查一次默认地址。')
    assert.deepEqual(reads, [tasks[2].session])
    await page.reload()
    await press(page.getByTestId('back-to-parent'))
    await trigger.waitFor()
    assert.equal(await input.inputValue(), '请汇总各项检查结果。')
    await press(trigger)
    await panel.getByText(tasks[2].title, { exact: true }).waitFor()
    assert.deepEqual(errors, [])
    await context.close()
  }
})

test('only custom summary plugins add a checklist and row count; native tool records stay intact', { timeout: 30000 }, async t => {
  const { page, context, errors } = await site.open()
  t.after(() => context.close())
  page.setDefaultTimeout(8000)
  await page.getByTestId('empty-session').waitFor()
  const transcript = page.getByTestId('transcript')
  const trigger = page.getByTestId('session-summary')
  const panel = page.getByTestId('summary-panel')
  const wire = new Wire()
  await wire.connect()
  t.after(() => wire.close())
  await trigger.click()
  await panel.getByText('No summary for this session').waitFor()
  await trigger.click()
  await installPlugins(['worker'])
  const dir = join(process.env.MOGU_STATE_DIR, 'plugins')
  const options = { flag: 'wx', mode: 0o600 }
  const checklist = await readFile(new URL('../../internal/daemon/testdata/updatePlan.lua', import.meta.url))
  await writeFile(join(dir, 'updatePlan.lua'), checklist, options)
  await writeFile(join(dir, 'warnings.lua'), `return {id="warnings", description="Test", onLoad=function(m)
    m.summary.register("issues", {title="WARNINGS", emptyText="No warnings", countRows=true, render=function() return {} end})
  end}`, options)
  for (const id of ['updatePlan', 'warnings']) await wire.call('plugins.setEnabled', { id, enabled: true })
  await trigger.click()
  const warnings = panel.getByRole('heading', { name: /^WARNINGS\s*0$/ })
  await warnings.waitFor()
  await panel.getByText('No warnings', { exact: true }).waitFor()
  await panel.getByText('Empty', { exact: true }).waitFor()
  const draft = await panel.boundingBox()
  const first = await panel.getByText('PLAN', { exact: true }).boundingBox()
  const last = await panel.getByText('No warnings', { exact: true }).boundingBox()
  const top = first.y - draft.y
  const bottom = draft.y + draft.height - last.y - last.height
  assert.ok(Math.abs(top - bottom) <= 2, `Unbalanced heading and last line: ${top}, ${bottom}`)
  for (const label of ['Empty', 'WARNINGS', 'No warnings']) {
    const { x } = await panel.getByText(label, { exact: true }).boundingBox()
    assert.equal(x, first.x, `${label} should line up with the first heading`)
  }
  const emptyFold = panel.getByRole('button', { name: /PLAN/ })
  await emptyFold.click()
  await panel.getByText('Empty', { exact: true }).waitFor({ state: 'detached' })
  await warnings.waitFor()
  await trigger.click()
  // Verify both the live and the finished projection, even if events are batched.
  const hold = join(process.env.MOGU_TEST_DIR, 'hold-plan-result')
  await writeFile(hold, '', { flag: 'wx' })
  try {
    await send(page, '/mogu-plan')
    const running = transcript.locator('[data-tool="update_plan"][data-status="running"]')
    await running.waitFor()
    assert.equal(await running.locator('[data-display-marker]').count(), 0)
  } finally {
    await unlink(hold)
  }
  await transcript.getByText('Plan ready', { exact: true }).waitFor()
  const native = transcript.locator('[data-testid="tool-card"][data-tool="update_plan"]')
  await native.waitFor()
  assert.equal(await native.locator('[data-display-source]').count(), 0)
  await trigger.click()
  await warnings.waitFor()
  await panel.getByText('No warnings', { exact: true }).waitFor()
  const heading = panel.getByRole('heading', { name: /^PLAN\s*1\/3$/ })
  const fold = panel.getByRole('button', { name: /PLAN/ })
  await heading.getByText('PLAN', { exact: true }).waitFor()
  await heading.getByText('1/3', { exact: true }).waitFor()
  assert.equal(await fold.getAttribute('aria-expanded'), 'false', 'the draft fold follows its first session')
  await fold.click()
  assert.equal(await fold.getAttribute('aria-expanded'), 'true')
  await panel.getByText('Read the fixture files', { exact: true }).waitFor()
  await panel.getByText('Verify with screenshots', { exact: true }).waitFor()
  const list = panel.locator('ul').filter({ hasText: 'Read the fixture files' })
  assert.equal(await list.locator('button,input,[role=checkbox]').count(), 0)
  assert.equal(await list.locator('[data-display-marker]').count(), 3)
  assert.equal(await list.locator('[data-display-loading]').count(), 1)
  const spinner = list.getByRole('img', { name: 'in_progress', exact: true }).locator('svg')
  assert.ok(await spinner.evaluate(el => el.getAnimations().some(animation => animation.playState === 'running')))
  const pending = list.getByRole('img', { name: 'pending', exact: true })
  assert.ok(await pending.evaluate(el => {
    const box = el.firstElementChild
    return el.childElementCount === 1 && el.parentElement.childElementCount === 2 &&
      !box.childElementCount && !box.textContent && getComputedStyle(box).borderTopWidth !== '0px'
  }))
  assert.ok(await list.evaluate(el => {
    const [done, , pending] = el.querySelectorAll('[data-display-marker]')
    const text = getComputedStyle(done.nextElementSibling)
    const rows = [...el.children]
    return text.textDecorationLine.includes('line-through') && text.color === getComputedStyle(pending.firstElementChild).color &&
      done.querySelector('svg path')?.getTotalLength() > 0 &&
      !pending.firstElementChild.childElementCount && rows.every((row, i) => {
        const style = getComputedStyle(row)
        return style.borderTopWidth === '0px' && style.borderBottomWidth === '0px' &&
          (!i || row.getBoundingClientRect().top - rows[i - 1].getBoundingClientRect().bottom === 1)
      })
  }))
  const box = await panel.boundingBox()
  const title = await heading.getByText('PLAN', { exact: true }).boundingBox()
  const marker = await panel.getByRole('img', { name: 'completed' }).boundingBox()
  assert.equal(title.x - box.x, first.x - draft.x, 'use the same inset for live and empty headings')
  assert.equal(marker.x, title.x, 'checklist aligns with heading')
  const arrow = fold.locator('svg')
  const chevron = await arrow.boundingBox()
  const task = panel.locator('li [dir="auto"]').filter({ hasText: 'Port the sidebar renderer' })
  const text = await task.boundingBox()
  const right = box.x + box.width
  assert.ok(right - (chevron.x + chevron.width) <= 14, 'chevron stays at the right edge')
  assert.equal(right - (text.x + text.width), title.x - box.x, 'task text uses the same inset on both sides')
  await panel.hover()
  assert.equal(await page.getByTestId('summary-pin').count(), 0)
  const disclosure = await fold.boundingBox()
  assert.ok(disclosure.width >= 24 && disclosure.height >= 24, 'fold remains easy to click')
  await heading.click()
  assert.equal(await fold.getAttribute('aria-expanded'), 'true')
  assert.deepEqual(await arrow.boundingBox(), chevron)
  assert.deepEqual(await task.boundingBox(), text)
  const input = page.getByTestId('composer-input')
  await input.focus()
  await arrow.click()
  await panel.getByText('Read the fixture files', { exact: true }).waitFor({ state: 'detached' })
  assert.equal(await fold.getAttribute('aria-expanded'), 'false')
  assert.ok(await input.evaluate(el => el === document.activeElement))
  assert.ok(await native.isVisible())
  await fold.click()
  await panel.getByText('Read the fixture files', { exact: true }).waitFor()
  assert.ok(await input.evaluate(el => el === document.activeElement))
  await wire.call('plugins.setEnabled', { id: 'updatePlan', enabled: false })
  await heading.waitFor({ state: 'detached' })
  await warnings.waitFor()
  await wire.call('plugins.setEnabled', { id: 'warnings', enabled: false })
  // With only the shipped Worker plugin enabled, neither tool adds a summary.
  await panel.getByText('No summary for this session').waitFor()
  await trigger.click()
  await panel.waitFor({ state: 'detached' })
  assert.ok(await native.isVisible())
  const underTranscript = page.getByTestId('under-transcript')
  assert.ok(await underTranscript.getByTestId('composer-input').isVisible())
  assert.doesNotMatch(await underTranscript.innerText(), /\bPLAN\b|Port the sidebar renderer/)
  // Exercise both generic update_plan entry points: fold/unfold the card and open Inspector details.
  const toolSummary = native.getByTestId('tool-summary')
  const summaryBefore = await toolSummary.innerText()
  assert.match(summaryBefore, /Plan updated/)
  const toolToggle = native.getByTestId('tool-toggle')
  await toolToggle.click()
  await native.getByTestId('tool-body').getByText('Plan updated', { exact: true }).waitFor()
  await toolToggle.click()
  await native.getByTestId('tool-body').waitFor({ state: 'detached' })
  assert.equal(await toolSummary.innerText(), summaryBefore)
  await native.getByTestId('tool-view').click()
  const detail = page.getByTestId('inspector').getByTestId('tool-detail')
  await detail.waitFor()
  assert.equal((await detail.getByTestId('tool-detail-output').innerText()).trim(), 'Plan updated')
  assert.equal(await detail.locator('[data-display-raw]').count(), 0)
  assert.doesNotMatch(await detail.innerText(), /@host/)
  for (const sectionName of [/^(Arguments|参数)$/i, /^(Details|详情)$/i]) {
    const section = detail.locator('section').filter({ has: page.getByRole('button', { name: sectionName }) })
    await section.getByRole('button', { name: sectionName }).click()
    const { plan } = JSON.parse(await section.locator('pre').innerText())
    assert.deepEqual(plan.map(step => step.status), ['completed', 'in_progress', 'pending'])
    assert.match(plan[1].goal, /^Port the sidebar renderer/)
  }
  await page.keyboard.press('Escape')
  await detail.waitFor({ state: 'detached' })
  await wire.call('plugins.setEnabled', { id: 'worker', enabled: false })
  assert.deepEqual(errors, [])
})
