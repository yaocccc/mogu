import { test } from 'node:test'
import assert from 'node:assert/strict'
import { unlink, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { browserFixture, installPlugins, send, Wire } from './helpers.mjs'

const site = browserFixture()
const widget = { kind: 'summary', id: 'updatePlan.plan', title: 'Plan' }

// Keep the real session, subscription, transcript and header. Only the
// registration and summary are fixtures so we can force long content.
for (const phone of [false, true]) {
  test(`session Summary stays inside the ${phone ? 'phone' : 'desktop'} viewport`, { timeout: 30000 }, async t => {
    const reads = []
    let update = 'Initial'
    const long = { kind: 'summary', id: 'notes.review', title: 'LongTitle'.repeat(8) }
    const { page, context, errors } = await site.open(phone ? { width: 320, height: 640 } : undefined, {
      hasTouch: phone, isMobile: phone, locale: phone ? 'zh-CN' : 'en-US',
      routeRPC() {
        let info
        return {
          request(f) {
            if (f.method === 'daemon.info') info = f.id
            if (f.method !== 'session.summary') return
            reads.push(f.params)
            const blocks = [{ kind: 'text', text: `${update}\n` + 'Port the sidebar renderer\n'.repeat(100) }]
            const cards = [{ id: widget.id, title: widget.title, text: '', blocks }]
            if (phone) cards.push({ id: long.id, title: long.title, text: '', blocks: [{ kind: 'list', rows: [
              { marker: [{ text: '☐' }], spans: [{ text: 'LongTask'.repeat(10) }] },
            ] }] })
            return { id: f.id, result: { revision: 1, cards } }
          },
          response(f) {
            if (f.id !== info || !f.result) return
            f.result.pluginWidgets = [...(f.result.pluginWidgets ?? []), widget, ...(phone ? [long] : [])]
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
    await page.getByTestId('home').waitFor()
    assert.equal(await trigger.count(), 0)
    if (phone) {
      await page.getByTestId('composer-input').fill('/mogu-plan')
      await page.getByTestId('send').tap()
    } else await send(page, '/mogu-plan')
    await page.getByTestId('transcript').getByText('Plan ready', { exact: true }).waitFor()
    await trigger.waitFor()
    assert.equal(reads.length, 0)
    async function checkRightmost(side) {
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
        if (await other.getAttribute('data-testid') === 'session-summary') continue
        const box = await other.boundingBox()
        assert.ok(box.x + box.width <= button.x)
      }
      assert.ok(side === 'right' ? toggle.x >= title.x + title.width : toggle.x + toggle.width <= title.x)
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
    async function checkPanel() {
      // Measure after the layout change and its ResizeObserver callbacks.
      await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
      const button = await trigger.boundingBox()
      const bounds = await panel.boundingBox()
      const area = await transcript.boundingBox()
      const bottom = await composer.boundingBox()
      const { width, height } = page.viewportSize()
      assert.ok(bounds && bounds.x >= area.x && bounds.x + bounds.width <= width && bounds.y + bounds.height <= height)
      assert.ok(phone ? bounds.width <= width - 48 : Math.abs(bounds.width - 320) <= 3, `Summary width: ${bounds.width}`)
      assert.ok(Math.abs(bounds.x + bounds.width - button.x - button.width) <= 2)
      const gap = bounds.y - button.y - button.height
      assert.ok(gap >= 0 && gap <= 10, `Summary gap: ${gap}`)
      assert.ok(bounds.height > 40 && bounds.y + bounds.height < bottom.y, `Summary bottom ${bounds.y + bounds.height}, composer ${bottom.y}`)
    }
    const edge = await checkRightmost('left')
    const before = await transcript.boundingBox()
    if (phone) await trigger.tap({ position: edge })
    else await trigger.press('Enter')
    await panel.getByRole('heading', { name: 'Plan', exact: true }).waitFor()
    assert.ok(await panel.evaluate(focused))
    assert.ok(reads[0].session && Number.isInteger(reads[0].bindingEpoch))
    assert.deepEqual(await transcript.boundingBox(), before)
    await checkPanel()
    assert.ok(await panel.evaluate(el => {
      el.scrollTop = el.scrollHeight
      return el.scrollTop > 0 && el.scrollWidth <= el.clientWidth
    }))
    if (phone) {
      for (const value of [long.title, 'LongTask'.repeat(10)]) {
        assert.ok(await panel.getByText(value, { exact: true }).evaluate(el => {
          const text = el.getBoundingClientRect()
          const row = el.closest('button,li').getBoundingClientRect()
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
    if (phone) await trigger.tap()
    else await trigger.click()
    await panel.waitFor({ state: 'detached' })
    assert.equal(await trigger.getAttribute('aria-expanded'), 'false')
    await trigger.press('Enter')
    await panel.waitFor()
    assert.ok(await panel.evaluate(focused))
    await page.keyboard.press('Shift+Tab')
    assert.ok(await trigger.evaluate(focused))
    await page.keyboard.press('Tab')
    assert.ok(await panel.evaluate(focused))
    await page.keyboard.press('Escape')
    await panel.waitFor({ state: 'detached' })
    assert.ok(await trigger.evaluate(focused))
    await trigger.press('Space')
    await panel.waitFor()
    await input.press('Escape')
    await panel.waitFor({ state: 'detached' })
    assert.ok(await input.evaluate(focused))
    await page.evaluate(() => localStorage.setItem('mogu.web.v1:pref:sidebarSide', '"right"'))
    await page.reload()
    // The phone's drawer toggle stays on the left even for a right drawer.
    const position = await checkRightmost(phone ? 'left' : 'right')
    if (phone) await trigger.tap({ position })
    else await trigger.click({ position })
    await panel.getByRole('heading', { name: 'Plan', exact: true }).waitFor()
    await checkPanel()
    if (phone) await checkDrawer()
    else {
      await header.getByTestId('hide-sidebar').click()
      await header.getByTestId('show-sidebar').waitFor()
      await checkPanel()
    }
    assert.deepEqual(errors, [])
  })
}

test('updatePlan renders the session plan in the transcript and Summary', { timeout: 30000 }, async t => {
  const { page, context, errors } = await site.open()
  t.after(() => context.close())
  page.setDefaultTimeout(8000)
  await page.getByTestId('home').waitFor()
  const transcript = page.getByTestId('transcript')
  const trigger = page.getByTestId('session-summary')
  const panel = page.getByTestId('summary-panel')
  const wire = new Wire()
  await wire.connect()
  t.after(() => wire.close())
  await installPlugins(['updatePlan'])
  // Finished-first cards stay folded. Observe the live list before allowing
  // the fixture to finish, even when mogud batches adjacent native events.
  const hold = join(process.env.MOGU_TEST_DIR, 'hold-plan-result')
  await writeFile(hold, '', { flag: 'wx' })
  try {
    await send(page, '/mogu-plan')
    const running = transcript.locator('[data-tool="update_plan"][data-status="running"]')
    await running.getByText('Read the fixture files', { exact: true }).waitFor()
    assert.equal(await running.locator('[data-display-marker]').count(), 3)
  } finally {
    await unlink(hold)
  }
  await transcript.getByText('Plan ready', { exact: true }).waitFor()
  await trigger.click()
  const heading = panel.getByRole('heading', { name: /^PLAN\s*1\/3$/ })
  const fold = heading.getByRole('button')
  await fold.getByText('PLAN', { exact: true }).waitFor()
  await fold.getByText('1/3', { exact: true }).waitFor()
  assert.equal(await fold.getAttribute('aria-expanded'), 'true')
  for (const view of [transcript, panel]) {
    await view.getByText('Read the fixture files', { exact: true }).waitFor()
    await view.getByText('Verify with screenshots', { exact: true }).waitFor()
    const list = view.locator('ul').filter({ hasText: 'Read the fixture files' })
    assert.equal(await list.locator('button,input,[role=checkbox]').count(), 0)
    assert.equal(await list.locator('[data-display-marker]').count(), 3)
    assert.equal(await list.locator('svg,[data-display-loading]').count(), 0)
    for (const name of ['in_progress', 'pending']) {
      const marker = list.getByRole('img', { name, exact: true })
      assert.ok(await marker.evaluate(el => {
        const box = el.firstElementChild
        return el.childElementCount === 1 && el.parentElement.childElementCount === 2 &&
          !box.childElementCount && !box.textContent && getComputedStyle(box).borderTopWidth !== '0px'
      }))
    }
    assert.ok(await list.evaluate(el => {
      const [done, , pending] = el.querySelectorAll('[data-display-marker]')
      const text = getComputedStyle(done.nextElementSibling)
      const rows = [...el.children]
      return text.textDecorationLine.includes('line-through') && text.color === getComputedStyle(pending.firstElementChild).color &&
        getComputedStyle(done.firstElementChild.firstElementChild).backgroundColor !== 'rgba(0, 0, 0, 0)' &&
        !pending.firstElementChild.childElementCount && rows.every((row, i) => {
          const style = getComputedStyle(row)
          return style.borderTopWidth === '0px' && style.borderBottomWidth === '0px' &&
            (!i || row.getBoundingClientRect().top - rows[i - 1].getBoundingClientRect().bottom === 1)
        })
    }))
  }
  const input = page.getByTestId('composer-input')
  await input.focus()
  await fold.click()
  await panel.getByText('Read the fixture files', { exact: true }).waitFor({ state: 'detached' })
  assert.equal(await fold.getAttribute('aria-expanded'), 'false')
  assert.ok(await input.evaluate(el => el === document.activeElement))
  assert.ok(await transcript.getByText('Read the fixture files', { exact: true }).isVisible())
  await fold.click()
  await panel.getByText('Read the fixture files', { exact: true }).waitFor()
  assert.ok(await input.evaluate(el => el === document.activeElement))
  await wire.call('plugins.setEnabled', { id: 'updatePlan', enabled: false })
  await panel.waitFor({ state: 'detached' })
  await trigger.waitFor({ state: 'detached' })
  assert.deepEqual(errors, [])
})
