// Install plugins only in this suite's isolated state directory.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { browserFixture, closeSettings, holdRow, pairPage, send, shot, waitBeforeDeadline, Wire, installPlugins } from './helpers.mjs'

const site = browserFixture(() => installPlugins(['todo']))

/** phonePage pairs a page on a touch phone; its page errors join the test's. */
async function phonePage(t, errors, viewport, timeout, locale) {
  const phone = await site.browser.newContext({ viewport, isMobile: true, hasTouch: true, ...(locale && { locale }) })
  t.after(() => phone.close())
  const mobile = await phone.newPage()
  mobile.on('pageerror', e => errors.push(String(e)))
  mobile.setDefaultTimeout(timeout)
  await pairPage(mobile, site.base)
  return mobile
}

test('disabled built-in quota is read-only in both locales; Todo stays a plugin and update_plan opens generic tool details', async t => {
  for (const locale of ['en-US', 'zh-CN']) {
    const { page, context, errors } = await site.open(undefined, { locale })
    t.after(() => context.close())
    page.setDefaultTimeout(8000)
    const home = page.getByTestId('widget-card:todo.tasks')
    await home.getByRole('heading', { name: 'TODO', exact: true }).waitFor()
    await send(page, '/setting')
    await page.getByTestId('settings-tab-plugins').click()
    const plugin = page.locator('[data-plugin="todo"]')
    assert.equal(await plugin.locator('[data-plugin-name]').textContent(), 'Todo')
    const description = await plugin.locator('[data-plugin-description]').innerText()
    assert.equal(/[\u4e00-\u9fff]/.test(description), locale === 'zh-CN', description)
    assert.equal(await page.locator('[data-plugin="quota"], [data-plugin="planUsage"]').count(), 0)
    assert.equal(await page.locator('[data-plugin="plan"]').count(), 0)
    assert.equal(await plugin.locator('[data-widget-toggle]').count(), 2)

    // This is the unmodified --no-plan-usage sandbox, not a fixture response.
    const tab = page.getByTestId('settings-tab-usage')
    assert.equal(await tab.innerText(), locale === 'zh-CN' ? '套餐额度' : 'Plan quota')
    await tab.click()
    await page.locator('[data-usage-unavailable]').filter({ hasText: '--no-plan-usage' }).waitFor()
    assert.ok(await page.locator('[data-usage-toggle]').isDisabled())
    assert.ok(await page.locator('[data-meter-toggle]').isEnabled())
    await page.getByTestId('settings-tab-dashboard').click()
    assert.equal(await page.locator('[data-widget="meter:quota"]').count(), 0)
    assert.match(await page.locator('[data-widget="card:todo.tasks"]').innerText(), /TODO/)
    await closeSettings(page)
    assert.equal(await page.getByTestId('plugin-footer').count(), 0)
    assert.equal(await page.getByTestId('widget-meter:quota').count(), 0)
    await send(page, '/mogu-plan')
    const transcript = page.getByTestId('transcript')
    await transcript.getByText('Plan ready', { exact: true }).waitFor({ timeout: 15000 })
    const bottom = page.getByTestId('under-transcript')
    assert.ok(await bottom.getByTestId('composer-input').isVisible())
    assert.equal(await bottom.getByTestId('todo').count(), 0)
    assert.doesNotMatch(await bottom.innerText(), /\bPLAN\b|Port the sidebar renderer/)
    assert.equal(await page.getByTestId('sidebar-checklists').count(), 0)

    const card = transcript.locator('[data-testid="tool-card"][data-tool="update_plan"]')
    await card.waitFor()
    assert.equal(await card.locator('[data-display-source]').count(), 0)
    // Exercise both entry points: expand and collapse, or inspect the stub directly.
    if (locale === 'en-US') {
      const summary = card.getByTestId('tool-summary')
      const before = await summary.innerText()
      assert.match(before, /Plan updated/)
      const toggle = card.getByTestId('tool-toggle')
      await toggle.click()
      await card.getByTestId('tool-body').getByText('Plan updated', { exact: true }).waitFor()
      await toggle.click()
      assert.equal(await summary.innerText(), before)
    }
    await card.getByTestId('tool-view').click()
    const detail = page.getByTestId('inspector').getByTestId('tool-detail')
    assert.equal((await detail.getByTestId('tool-detail-output').innerText()).trim(), 'Plan updated')
    assert.equal(await detail.locator('[data-display-raw]').count(), 0)
    assert.doesNotMatch(await detail.innerText(), /@host/)
    for (const name of [/^(Arguments|参数)$/i, /^(Details|详情)$/i]) {
      const section = detail.locator('section').filter({ has: page.getByRole('button', { name }) })
      await section.getByRole('button', { name }).click()
      const { plan } = JSON.parse(await section.locator('pre').innerText())
      assert.deepEqual(plan.map(step => step.status), ['completed', 'in_progress', 'pending'])
      assert.match(plan[1].goal, /^Port the sidebar renderer/)
    }
    assert.deepEqual(errors, [])
  }
})

test('built-in plan quota syncs across desktop and phone while Dashboard visibility stays local', { timeout: 45000 }, async t => {
  // Only public RPC frames are replaced. No account, provider or usage
  // subscription is needed in the --no-plan-usage sandbox.
  const settings = { available: true, enabled: false, sources: [] }
  const writes = []
  const unexpected = []
  const quota = { id: 'quota', kind: 'meter', title: 'QUOTA' }
  const week = { instanceId: 'pi', provider: 'codex', item: 'week', label: 'Codex weekly', enabled: true }
  const hours = { ...week, item: '5h', label: 'Codex 5h' }
  function display() {
    if (!settings.enabled || !settings.sources.length) return
    return {
      title: 'QUOTA', popover: 'hover',
      meters: [{ label: week.label, short: 'Cx', percent: 62 }],
      details: hours.enabled ? [{ label: hours.label, value: '38%' }] : [],
    }
  }

  async function client(mobile) {
    let widgets, items, dashboard
    const registrations = () => settings.enabled ? [...widgets, quota] : widgets
    function snapshot() {
      const pluginMeters = [...(dashboard.pluginMeters ?? [])]
      const card = display()
      if (card) pluginMeters.push({ ...card, id: 'quota' })
      return { ...dashboard, pluginMeters }
    }
    const { page, context, errors } = await site.open(mobile ? { width: 320, height: 640 } : undefined, {
      hasTouch: mobile, isMobile: mobile, locale: mobile ? 'zh-CN' : 'en-US',
      routeRPC() {
        let info, subscribe
        return {
          request(f) {
            if (f.method === 'daemon.info') info = f.id
            if (f.method === 'dashboard.subscribe') subscribe = f.id
            if (!f.method.startsWith('usage.')) return
            if (f.method === 'usage.setEnabled') {
              writes.push([f.method, f.params])
              settings.enabled = f.params.enabled
            } else if (f.method === 'usage.setSource') {
              writes.push([f.method, f.params])
              hours.enabled = f.params.enabled
            } else if (f.method !== 'usage.settings') unexpected.push(f.method)
            return { id: f.id, result: settings }
          },
          response(f) {
            if (f.id === info && f.result) {
              widgets = f.result.pluginWidgets ?? []
              items = f.result.pluginSidebar ?? []
              f.result.pluginWidgets = registrations()
              f.result.pluginFooter = display()
              return f
            }
            const data = f.event === 'dashboard.changed' ? f.data : f.id === subscribe ? f.result : null
            if (data) {
              dashboard = data
              if (f.event) f.data = snapshot()
              else f.result = snapshot()
              return f
            }
          },
        }
      },
    })
    t.after(() => context.close())
    page.setDefaultTimeout(8000)
    await page.addInitScript(() => { window.__onRPCSocket = push => { window.pushRPC = push } })
    await page.reload()
    await page.getByTestId('widget-card:todo.tasks').waitFor()
    async function publish() {
      await page.evaluate(frames => frames.forEach(window.pushRPC), [
        { event: 'usage.settingsChanged', data: {} },
        { event: 'plugins.changed', data: { widgets: registrations() } },
        { event: 'plugins.sidebarChanged', data: { items, footer: display() } },
        { event: 'dashboard.changed', data: snapshot() },
      ])
    }
    await page.getByTestId('composer-input').fill('/setting')
    if (mobile) await page.getByTestId('send').tap()
    else await page.getByTestId('send').click()
    await page.getByTestId('settings-tab-usage').click()
    await page.locator('[data-usage-toggle]:not(:checked)').waitFor()
    return { page, publish, errors }
  }

  const desktop = await client(false)
  const phone = await client(true)
  const { page } = desktop
  const mobile = phone.page
  const publish = () => Promise.all([desktop.publish(), phone.publish()])
  await page.locator('[data-usage-toggle]').click()
  await page.locator('[data-usage-toggle]:checked').waitFor()
  await publish()
  await mobile.locator('[data-usage-toggle]:checked').waitFor()
  assert.match(await mobile.getByTestId('settings-usage').innerText(), /自动/)
  await page.getByTestId('settings-tab-plugins').click()
  await page.locator('[data-plugin="todo"]').waitFor()
  assert.equal(await page.locator('[data-plugin="quota"], [data-widget-toggle="meter:quota"]').count(), 0)
  await page.getByTestId('settings-tab-dashboard').click()
  assert.match(await page.locator('[data-widget="meter:quota"]').innerText(), /QUOTA/)
  await closeSettings(page)
  const card = page.getByTestId('widget-meter:quota')
  const footer = page.getByTestId('plugin-footer')
  assert.equal(await card.count(), 0, 'an empty registration has no grid cell')

  settings.sources = [week, hours]
  await publish()
  await card.getByText('62%').waitFor()
  await mobile.locator('[data-usage-source]').nth(1).waitFor()
  assert.ok(await mobile.getByTestId('settings-usage').evaluate(el =>
    el.scrollWidth <= el.clientWidth && el.getBoundingClientRect().right <= innerWidth))
  for (const [trigger, detail] of [[card, 'plugin-meter-detail'], [footer, 'plugin-footer-detail']]) {
    await trigger.getByRole('button', { name: /^QUOTA:/ }).click()
    await page.getByTestId(detail).getByText('38%').waitFor()
    await page.keyboard.press('Escape')
    await page.getByTestId(detail).waitFor({ state: 'hidden' })
  }

  await send(page, '/setting')
  await page.getByTestId('settings-tab-usage').click()
  await page.locator('[data-usage-source]:checked').nth(1).waitFor()
  await mobile.locator('[data-usage-source]').nth(1).tap()
  await mobile.locator('[data-usage-source]:not(:checked)').waitFor()
  await publish()
  await page.locator('[data-usage-source]:not(:checked)').waitFor()
  assert.ok(await page.locator('[data-usage-source]').first().isChecked())
  await page.locator('[data-meter-toggle]').uncheck()
  await page.getByTestId('settings-tab-dashboard').click()
  assert.equal(await page.locator('[data-widget="meter:quota"] input').isChecked(), false)
  assert.ok(await mobile.locator('[data-meter-toggle]').isChecked())
  await closeSettings(page)
  await card.waitFor({ state: 'detached' })
  await page.reload()
  await page.getByTestId('widget-card:todo.tasks').waitFor()
  assert.equal(await card.count(), 0)
  await footer.getByRole('button', { name: /Codex weekly 62%/ }).click()
  const detail = page.getByTestId('plugin-footer-detail')
  await detail.getByText('62%').waitFor()
  assert.doesNotMatch(await detail.innerText(), /Codex 5h/)
  await mobile.locator('[data-usage-toggle]').tap()
  await mobile.locator('[data-usage-toggle]:not(:checked)').waitFor()
  await publish()
  await footer.waitFor({ state: 'detached' })
  await detail.waitFor({ state: 'hidden' })
  assert.deepEqual(writes, [
    ['usage.setEnabled', { enabled: true }],
    ['usage.setSource', { instanceId: 'pi', provider: 'codex', item: '5h', enabled: false }],
    ['usage.setEnabled', { enabled: false }],
  ])
  assert.deepEqual([...unexpected, ...desktop.errors, ...phone.errors], [])
})

test('custom Dashboard meters and a legacy minimal footer show independent styled details on hover and tap', { timeout: 30000 }, async t => {
  const id = 'meterDemo'
  const literal = '<svg onload="window.meterRan=1"></svg>**raw**'
  await writeFile(join(process.env.MOGU_STATE_DIR, 'plugins', id + '.lua'), `return {id="${id}", setup=function(m)
    m.dashboard.meters({title="Build capacity", variant="compact", popover="hover",
      render=function() return {{label="Workers", percent=42}} end,
      details=function() return {{label="Source", spans={{text='${literal}', italic=true}}}} end})
  end}`, { flag: 'wx', mode: 0o600 })
  const wire = new Wire()
  await wire.connect()
  t.after(async () => {
    try { await wire.call('plugins.setEnabled', { id, enabled: false }) } finally { wire.close() }
  })
  await wire.call('plugins.setEnabled', { id, enabled: true })
  // Keep the real Lua Dashboard meter. Only an older daemon could also
  // provide this styled footer; simulate its public daemon.info response.
  const usage = []
  function routeRPC() {
    let info
    return {
      request(f) {
        if (f.method === 'daemon.info') info = f.id
        if (f.method.startsWith('usage.')) usage.push(f.method)
      },
      response(f) {
        if (f.id !== info || !f.result) return
        f.result.features = f.result.features.filter(feature => feature !== 'usageSettingsV1')
        f.result.pluginFooter = {
          title: 'Cache status', variant: 'minimal', popover: 'hover',
          meters: [{ label: 'Disk', percent: 73 }, { label: 'Memory', percent: 25 }],
          details: [{ label: 'Index', value: 'Warm <v2>', spans: [
            { text: 'Warm', bold: true }, { text: ' ' }, { text: '<v2>', code: true },
          ] }],
        }
        return f
      },
    }
  }
  const { page, context, errors } = await site.open(undefined, { routeRPC })
  t.after(() => context.close())
  page.setDefaultTimeout(6000)
  await send(page, '/setting')
  await page.getByTestId('settings-tab-usage').click()
  assert.match(await page.getByTestId('settings-usage').innerText(), /Plugins/)
  await closeSettings(page)
  const dashboard = p => p.getByRole('button', { name: /^Build capacity:/ })
  const footer = p => p.getByRole('button', { name: /^Cache status:/ })
  const surfaces = [[dashboard, 'Build capacity', literal], [footer, 'Cache status', 'Warm']]
  const outside = page.getByTestId('composer-input')
  await dashboard(page).getByText('Workers').waitFor()
  await dashboard(page).getByText('42%').waitFor()
  await footer(page).getByText('73%').waitFor()
  await footer(page).getByText('+1').waitFor()

  for (const [trigger, title] of surfaces) {
    const button = trigger(page)
    const detail = page.getByRole('region', { name: title, exact: true })
    await button.hover()
    await page.waitForTimeout(50)
    assert.equal(await detail.isVisible(), false, 'brief hover should not open ' + title)
    await detail.waitFor()
    if (trigger === dashboard) {
      await detail.getByText('Source').waitFor()
      const raw = detail.getByText(literal, { exact: true })
      assert.equal(await raw.evaluate(el => getComputedStyle(el).fontStyle), 'italic')
      assert.equal(await detail.locator('svg').count(), 0)
      assert.equal(await page.evaluate(() => window.meterRan), undefined)
      assert.doesNotMatch(await detail.innerText(), /Index/)
    } else {
      await detail.getByText('Memory').waitFor()
      await detail.getByText('25%').waitFor()
      await detail.getByText('Index').waitFor()
      const warm = detail.getByText('Warm', { exact: true })
      assert.ok(await warm.evaluate(el => Number(getComputedStyle(el).fontWeight) >= 700))
      assert.equal(await detail.locator('code').innerText(), '<v2>')
      assert.doesNotMatch(await detail.innerText(), /Source/)
    }
    await outside.hover()
    await detail.waitFor({ state: 'hidden' })
    await button.hover()
    await detail.waitFor()
    await button.click()
    await outside.hover()
    await page.waitForTimeout(300) // Past the unpinned leave delay.
    assert.ok(await detail.isVisible(), title + ' should stay pinned')
    if (trigger === dashboard) await page.keyboard.press('Escape')
    else await outside.click()
    await detail.waitFor({ state: 'hidden' })
  }

  const phone = await site.open({ width: 320, height: 640 }, { isMobile: true, hasTouch: true, routeRPC })
  t.after(() => phone.context.close())
  const mobile = phone.page
  mobile.setDefaultTimeout(6000)
  for (const [trigger, title, value] of surfaces) {
    if (trigger === footer) await mobile.getByTestId('show-sidebar').tap()
    const detail = mobile.getByRole('region', { name: title, exact: true })
    await trigger(mobile).tap()
    await detail.getByText(value, { exact: true }).waitFor()
    assert.ok(await detail.evaluate(el => {
      const r = el.getBoundingClientRect()
      return r.left >= 0 && r.top >= 0 && r.right <= innerWidth && r.bottom <= innerHeight && el.scrollWidth <= el.clientWidth
    }), title + ' must fit the narrow viewport')
    await trigger(mobile).tap()
    await detail.waitFor({ state: 'hidden' })
  }
  assert.deepEqual(usage, [])
  assert.deepEqual([...errors, ...phone.errors], [])
})

test('a single plugin reload keeps the previous version on a bad edit and refreshes other clients', { timeout: 30000 }, async t => {
  const wire = new Wire()
  await wire.connect()
  const id = 'versionDemo'
  const path = join(process.env.MOGU_STATE_DIR, 'plugins', id + '.lua')
  const source = version => '-- @name Demo ' + version + '\n-- @version ' + version + '\n' +
    'return {id="versionDemo", setup=function(m)\n' +
    '  m.command("probe", function(ctx) ctx:notify("' + version + '") end)\n' +
    '  m.sidebar.register("info",{title="Version", render=function() return "Build ' + version + '" end})\n' +
    'end}'
  await writeFile(path, source('1.0'), { flag: 'wx', mode: 0o600 })
  await wire.call('plugins.setEnabled', { id, enabled: true })
  t.after(async () => {
    try { await wire.call('plugins.setEnabled', { id, enabled: false }) } finally { wire.close() }
  })
  const { page, context, errors } = await site.open(undefined, { locale: 'en-US' })
  t.after(() => context.close())
  page.setDefaultTimeout(6500)
  const peer = await site.open(undefined, { locale: 'zh-CN' })
  t.after(() => peer.context.close())
  const observed = peer.page.getByTestId('plugin-sidebar')
  await observed.getByText('Build 1.0').waitFor({ timeout: 6500 })
  await send(page, '/setting')
  await page.getByTestId('settings-tab-plugins').click()
  const p = page.locator('[data-plugin="versionDemo"]')
  const status = p.locator('[data-plugin-status]')
  const reload = p.locator('[data-plugin-reload]')
  assert.match(await p.locator('[data-running-version]').innerText(), /1\.0/)
  await writeFile(path, '-- @name Demo 2.0\n-- @version 2.0\nreturn { secret_STRING_NEVER_DISPLAYED')
  await page.locator('[data-plugins-refresh]').click()
  await status.filter({ hasText: 'Reload needed' }).waitFor()
  assert.match(await p.locator('[data-file-version]').innerText(), /2\.0/)
  await reload.click()
  await p.locator('[data-plugin-diagnostic]').filter({ hasText: 'Lua syntax error' }).waitFor()
  assert.equal(await status.innerText(), 'Previous version running')
  assert.equal(await p.locator('[data-plugin-name]').innerText(), 'Demo 1.0')
  assert.doesNotMatch(await page.locator('body').innerText(), /secret_STRING_NEVER_DISPLAYED/)
  assert.equal((await wire.call('plugins.run', { name: id + '.probe' })).notify, '1.0')
  await writeFile(path, source('2.0'))
  await reload.click()
  await p.locator('[data-running-version]').filter({ hasText: '2.0' }).waitFor()
  assert.equal(await status.innerText(), 'Running')
  assert.equal(await p.locator('[data-plugin-diagnostic]').count(), 0)
  assert.equal((await wire.call('plugins.run', { name: id + '.probe' })).notify, '2.0')
  await observed.getByText('Build 2.0').waitFor({ timeout: 6500 })
  assert.deepEqual([...errors, ...peer.errors], [])
})

test('Todo on two clients: check and reopen in the sidebar and Dashboard, preserve drafts and reload', { timeout: 45000 }, async t => {
  const { page, context, errors } = await site.open(undefined, { locale: 'zh-CN' })
  t.after(() => context.close())
  page.setDefaultTimeout(8000)
  const home = page.getByTestId('widget-card:todo.tasks')
  const side = page.getByTestId('sidebar-checklists')
  const task = (panel, name, checked = false) => panel.getByRole('checkbox', { name, checked, exact: true })
  const a = 'Find the input', b = 'Bind **Escape** <kbd>', c = 'Check the change'
  const progress = async (panel, count) => {
    const header = panel.locator('header')
    await header.getByText(count, { exact: true }).waitFor()
    assert.equal(await header.getByRole('heading').innerText(), 'TODO')
    assert.match(await header.innerText(), /☑/)
    const titleBox = await header.getByRole('heading').boundingBox()
    const countBox = await header.getByText(count, { exact: true }).boundingBox()
    assert.ok(titleBox && countBox && countBox.x > titleBox.x + titleBox.width)
    assert.equal(await panel.getByTestId('plugin-action').count(), 0)
  }
  await home.getByText(/No tasks/).waitFor()
  assert.equal(await home.locator('code').innerText(), '/todo <task>')
  await progress(home, '0/0')
  for (const text of [a, b, c]) {
    await send(page, '/todo ' + text)
    await task(home, text).waitFor()
  }
  await task(side, c).waitFor()
  await progress(home, '0/3')
  await task(side, b).press('Space')
  await task(side, b, true).waitFor()
  await waitBeforeDeadline(async () => task(side, b, true).evaluate(el => el === document.activeElement), 4000, 'keyboard focus after a toggle')
  await page.keyboard.press('Space')
  await task(side, b, false).waitFor()
  await progress(home, '0/3')
  const fold = side.getByRole('button', { name: /待办事项.*0\/3/ })
  await fold.click()
  assert.equal(await fold.getAttribute('aria-expanded'), 'false')
  assert.equal(await task(side, a).isVisible(), false)
  await fold.click()
  await task(side, a).waitFor()
  assert.doesNotMatch(await side.innerText(), /#\d|Done/)
  await home.scrollIntoViewIfNeeded()
  const input = page.getByTestId('composer-input')
  await input.fill('草稿留在桌面端')

  const mobile = await phonePage(t, errors, { width: 390, height: 844 }, 8000, 'zh-CN')
  const phoneHome = mobile.getByTestId('widget-card:todo.tasks')
  const drawer = mobile.getByTestId('sidebar-checklists')
  await task(phoneHome, b).scrollIntoViewIfNeeded()
  const phoneDelete = task(phoneHome, b).locator('..').getByTestId('plugin-delete')
  const target = await phoneDelete.boundingBox()
  const icon = await phoneDelete.locator('svg').boundingBox()
  const header = await phoneHome.locator('header').boundingBox()
  assert.ok(target && target.width >= 44 && target.height >= 44)
  assert.ok(icon && header && Math.abs(icon.x + icon.width - header.x - header.width) < 1, 'align the delete icon with the progress count')
  await mobile.getByTestId('show-sidebar').tap()
  const first = task(drawer, a)
  await first.waitFor()
  await first.scrollIntoViewIfNeeded()
  const box = await first.boundingBox()
  assert.ok(box && box.width >= 240 && box.height >= 40, 'expected a full touch row')
  assert.ok(await drawer.evaluate(el => el.scrollHeight <= el.clientHeight + 1))
  await first.locator('[aria-hidden]').tap()
  await task(home, a, true).waitFor()
  await task(side, a, true).waitFor()
  await progress(home, '1/3')
  assert.equal(await input.inputValue(), '草稿留在桌面端')
  await task(home, b).click()
  await task(drawer, b, true).waitFor()
  await progress(home, '2/3')
  for (const client of [page, mobile]) {
    const list = client.getByTestId('sidebar-list')
    const label = await list.getByTestId('plugin-todo.tasks-label').boundingBox()
    const recent = await list.getByTestId('recent-label').boundingBox()
    const count = list.getByTestId('plugin-todo.tasks-count')
    assert.equal(await count.innerText(), '2/3')
    const right = await count.boundingBox()
    assert.equal(label.x, recent.x)
    assert.ok(right.x === label.x + label.width + 8 && right.y + right.height / 2 === label.y + label.height / 2)
    const tasks = await list.getByTestId('sidebar-checklists').boundingBox()
    const footer = await client.getByTestId('sidebar-footer').boundingBox()
    assert.equal(footer.y - (tasks.y + tasks.height), 4, 'short checklists leave only the divider gap')
    const rows = list.getByTestId('plugin-check')
    const top = await rows.first().boundingBox()
    const next = await rows.nth(1).boundingBox()
    const checkbox = await rows.first().locator('> [aria-hidden]').boundingBox()
    const text = await rows.first().locator('[dir=auto]').boundingBox()
    // The Dashboard checkbox is 14px with a 1px margin on each side.
    assert.equal(checkbox.x, label.x + 1, 'the whole task, including its checkbox, shares the sidebar inset')
    assert.equal(text.x, checkbox.x + checkbox.width + 9)
    assert.equal(next.y - top.y, top.height + 1)
    assert.equal(top.height, client === mobile ? 44 : 32)
    assert.equal(await rows.first().evaluate(el => getComputedStyle(el).fontSize), '14px')
  }
  console.log('sidebar TODO', await shot(page, 'sidebar-todo-section'), await shot(mobile, 'sidebar-todo-section-phone'))
  for (const panel of [drawer, side, home]) {
    assert.deepEqual(await panel.getByRole('checkbox').locator('[dir=auto]').allTextContents(), [a, b, c])
    assert.equal(await panel.getByRole('checkbox').count(), 3)
    for (const name of [a, b]) {
      const checked = task(panel, name, true)
      await checked.waitFor()
      assert.ok(await checked.isEnabled())
      const mark = checked.locator('> [aria-hidden]')
      assert.equal(await mark.textContent(), '')
      assert.equal(await mark.evaluate(el => getComputedStyle(el).borderWidth), '1px')
      // The sidebar shares the Dashboard checkbox: a filled green square.
      assert.equal(await mark.locator('span').count(), 1, 'filled checkbox')
      assert.equal(await mark.locator('svg').count(), 0)
      const color = await mark.evaluate(el => getComputedStyle(el).color)
      const [r, g, blue] = color.match(/\d+/g).map(Number)
      assert.ok(g > r && g > blue, 'expected a green checkbox, got ' + color)
      assert.equal((await mark.boundingBox()).width, 14)
      assert.equal(await mark.evaluate(el => getComputedStyle(el).textDecorationLine), 'none')
      assert.ok(await checked.locator('[dir=auto]').evaluate(el => el.classList.contains('text-dim')))
      assert.equal(await checked.evaluate(el => getComputedStyle(el).opacity), '1')
      assert.equal(await checked.locator('[dir=auto]').evaluate(el => getComputedStyle(el).textDecorationLine), 'line-through')
    }
    assert.ok(await task(panel, c).isEnabled())
  }
  for (const panel of [side, home]) {
    for (const row of [task(panel, b, true), task(panel, c)]) {
      for (const target of [row.locator('> [aria-hidden]'), row.locator('[dir=auto]')]) {
        await target.hover()
        assert.equal(await target.evaluate(el => getComputedStyle(el).cursor), 'pointer')
      }
    }
  }
  await task(drawer, b, true).locator('> [aria-hidden]').tap()
  await progress(home, '1/3')
  for (const panel of [drawer, side, home]) {
    const reopened = task(panel, b)
    await reopened.waitFor()
    assert.deepEqual(await panel.getByRole('checkbox').locator('[dir=auto]').allTextContents(), [a, b, c])
    assert.equal(await reopened.locator('[aria-hidden] :is(span,svg)').count(), 0, 'empty checkbox')
    assert.equal(await reopened.locator('[dir=auto]').evaluate(el => getComputedStyle(el).textDecorationLine), 'none')
    assert.equal(await reopened.locator('.text-dim.line-through').count(), 0)
  }
  await task(side, b).getByText(b).click()
  await progress(home, '2/3')
  assert.equal(await input.inputValue(), '草稿留在桌面端')
  await mobile.keyboard.press('Escape')
  await mobile.getByTestId('show-sidebar').waitFor()
  await phoneHome.scrollIntoViewIfNeeded()
  await task(phoneHome, c).tap({ trial: true })
  await progress(phoneHome, '2/3')
  const phoneInput = mobile.getByTestId('composer-input')
  const draft = '保留手机草稿'
  await phoneInput.fill(draft)
  await send(page, '/reload')
  await page.getByText(/mogud 配置和插件已重载|mogud config and plugins reloaded/).waitFor()
  await page.reload()
  await task(home, a, true).waitFor()
  await task(side, b, true).waitFor()
  await task(side, c).waitFor()
  await progress(home, '2/3')
  await send(page, '/todo_clear completed')
  await waitBeforeDeadline(async () => (await input.inputValue()) === '/todo_clear completed', 5000, 'restore invalid command')
  await progress(home, '2/3')
  await send(page, '/todo_clear done')
  await task(home, b, true).waitFor({ state: 'detached' })
  await task(side, c).waitFor()
  await progress(phoneHome, '0/1')
  await task(phoneHome, c).tap()
  await progress(home, '1/1')
  await task(side, c, true).waitFor()
  assert.equal(await side.getByRole('checkbox').count(), 1, 'last completed row disappeared')
  await task(home, c, true).getByText(c).click()
  await progress(phoneHome, '0/1')
  await task(side, c).waitFor()
  await send(page, '/todo_clear done')
  await page.getByTestId('toasts').getByRole('status').filter({ hasText: 'No completed tasks' }).waitFor()
  await progress(home, '0/1')
  await task(side, c).click()
  await progress(home, '1/1')
  await send(page, '/todo_clear')
  await home.getByText(/No tasks/).waitFor()
  await side.waitFor({ state: 'detached' })
  await progress(home, '0/0')
  await phoneHome.getByText(/No tasks/).waitFor()
  assert.equal(await phoneInput.inputValue(), draft)
  assert.equal(await mobile.locator('[data-role="user"]').count(), 0)

  // At phone width every task stays reachable, including after scrolling.
  await mobile.getByTestId('show-sidebar').tap()
  for (let id = 1; id <= 8; id++) {
    await send(page, '/todo Task ' + id)
    await task(home, 'Task ' + id).waitFor()
  }
  // Force overflow even with no Recent or Active sessions in the sandbox.
  await mobile.setViewportSize({ width: 320, height: 480 })
  const last = task(drawer, 'Task 8')
  const list = mobile.getByTestId('sidebar-checklists')
  const indicator = mobile.getByTestId('scroll-indicators')
  await indicator.waitFor({ state: 'detached' })
  const width = await list.evaluate(el => el.offsetWidth)
  await last.scrollIntoViewIfNeeded()
  await indicator.waitFor({ timeout: 3000 })
  assert.equal((await indicator.locator('div').first().boundingBox()).width, 3)
  assert.ok(await list.evaluate((el, w) => el.scrollTop > 0 && el.scrollWidth <= w && el.clientWidth === w, width))
  await indicator.waitFor({ state: 'detached', timeout: 5000 })
  assert.equal(await list.evaluate(el => el.clientWidth), width)
  await last.tap()
  await task(home, 'Task 8', true).waitFor()
  await task(home, 'Task 7').waitFor()
  await progress(home, '1/8')
  // Holding a task opens its menu without toggling the checkbox.
  const remove = (panel, name, checked) => task(panel, name, checked).locator('..').getByTestId('plugin-delete')
  const rightGap = button => button.evaluate(el => el.parentElement.getBoundingClientRect().right - el.getBoundingClientRect().right)
  const checkedTask = task(drawer, 'Task 8', true)
  await holdRow(mobile, checkedTask)
  await mobile.getByTestId('menu-delete-task').waitFor({ timeout: 3000 })
  assert.ok(await checkedTask.isVisible())
  await mobile.getByTestId('menu-delete-task').tap()
  await progress(home, '0/7')
  await task(side, 'Task 8', true).waitFor({ state: 'detached' })
  await task(drawer, 'Task 7').waitFor()
  await task(home, 'Task 1').click()
  await task(side, 'Task 1', true).waitFor()
  await progress(home, '1/7')
  await input.fill('删除不影响草稿')
  for (const [panel, name, checked, count] of [[side, 'Task 1', true, '0/6'], [home, 'Task 2', false, '0/5']]) {
    const row = task(panel, name, checked)
    const del = remove(panel, name, checked)
    await input.focus()
    await page.mouse.move(1, 1)
    await row.scrollIntoViewIfNeeded()
    const before = await row.boundingBox()
    const actions = panel === side ? del.locator('..') : del
    assert.equal(await actions.evaluate(el => getComputedStyle(el).opacity), '0')
    assert.equal(await del.evaluate(el => getComputedStyle(el).pointerEvents), 'none')
    await row.hover()
    assert.equal(await actions.evaluate(el => getComputedStyle(el).opacity), '1')
    assert.equal(await del.getAttribute('aria-label'), '删除任务 · ' + name)
    const after = await row.boundingBox()
    const cross = await del.boundingBox()
    assert.ok(before && after && cross && before.width === after.width && before.height === after.height)
    if (panel === side) {
      assert.equal(cross.x + cross.width, after.x + after.width - 4)
      assert.equal(cross.width, 24)
      assert.equal(cross.height, 24)
      assert.equal((await del.locator('svg').boundingBox()).width, 15)
    } else assert.ok(cross.x >= after.x + after.width - 1)
    assert.equal(await rightGap(del), 4)
    const padding = { x: cross.x + cross.width + 2, y: cross.y + cross.height / 2 }
    assert.ok(await del.evaluate((el, p) => {
      const hit = document.elementFromPoint(p.x, p.y)
      return el.parentElement.contains(hit) && !el.contains(hit)
    }, padding))
    await del.hover()
    assert.equal(await del.evaluate(el => getComputedStyle(el).cursor), 'pointer')
    const normal = await task(panel, 'Task 3').locator('[dir=auto]').evaluate(el => getComputedStyle(el).color)
    assert.equal(await del.locator('svg').evaluate(el => getComputedStyle(el).color), normal)
    const background = await del.evaluate(el => getComputedStyle(el).backgroundColor)
    assert.equal(background === 'rgba(0, 0, 0, 0)', panel === home)
    assert.equal(await del.evaluate(el => getComputedStyle(el).textDecorationLine), 'none')
    await del.click()
    await progress(home, count)
    for (const target of [home, side, drawer]) {
      await target.getByRole('checkbox', { name, exact: true }).waitFor({ state: 'detached' })
    }
    assert.equal(await input.inputValue(), '删除不影响草稿')
  }
  const keep = ['Task 3', 'Task 4', 'Task 5', 'Task 6', 'Task 7']
  assert.deepEqual(await drawer.getByRole('checkbox').locator('[dir=auto]').allTextContents(), keep)
  await page.reload()
  await progress(home, '0/5')
  assert.deepEqual(await home.getByRole('checkbox').locator('[dir=auto]').allTextContents(), keep)
  await task(home, 'Task 3').focus()
  await page.keyboard.press('Tab')
  const keyboardDelete = remove(home, 'Task 3')
  assert.ok(await keyboardDelete.evaluate(el => el === document.activeElement && getComputedStyle(el).opacity === '1'))
  await page.keyboard.press('Enter')
  await progress(home, '0/4')
  assert.equal(await phoneInput.inputValue(), draft)
  assert.deepEqual(errors, [])
})

test('individual plugin widgets, shared Dashboard controls and device-local Todo visibility', { timeout: 45000 }, async t => {
  const dir = join(process.env.MOGU_STATE_DIR, 'plugins')
  const wire = new Wire()
  await wire.connect()
  t.after(() => wire.close())
  await wire.call('plugins.run', { name: 'todo.todo_clear' })
  for (const [id, title] of [['buildStats', '构建进度'], ['storage', '磁盘用量']]) {
    const cards = id === 'buildStats' ? `
      m.dashboard.register("queue",{title="构建队列",render=function() return "Queued" end})
      m.dashboard.register("jobs",{title="构建结果",render=function() return "Passed" end})` : ''
    const description = id === 'buildStats' ? '查看构建进度、队列和运行结果' : '查看工作区磁盘使用率'
    await writeFile(join(dir, id + '.lua'), `-- @description ${description}
    return {id="${id}", setup=function(m)
      m.dashboard.meters({title="Usage", titleZh="${title}", render=function() return {{label="Total", percent=54}} end})
      ${cards}
    end}`, { flag: 'wx', mode: 0o600 })
    await wire.call('plugins.setEnabled', { id, enabled: true })
  }
  const { page, context, errors } = await site.open(undefined, { locale: 'zh-CN' })
  t.after(() => context.close())
  page.setDefaultTimeout(6000)
  const home = page.getByTestId('widget-card:todo.tasks')
  const side = page.getByTestId('sidebar-checklists')
  const toggle = id => page.locator(`[data-widget-toggle="${id}"]`)
  const order = id => page.locator(`[data-widget="${id}"]`)
  await home.getByText(/No tasks/).waitFor()
  await send(page, '/setting')
  await page.getByTestId('settings-tab-plugins').click()
  // The empty sidebar has no rows yet, but its switch is already available.
  await toggle('sidebar:todo.tasks').uncheck()
  assert.ok(await toggle('card:todo.tasks').isChecked())
  await closeSettings(page)
  await send(page, '/todo 核对首页布局')
  await home.getByText('核对首页布局').waitFor()
  assert.equal(await side.count(), 0)
  await send(page, '/setting')
  await page.getByTestId('settings-tab-plugins').click()
  await toggle('card:todo.tasks').uncheck()
  await toggle('sidebar:todo.tasks').check()
  await side.getByText('核对首页布局').waitFor()
  await home.waitFor({ state: 'detached' })
  assert.ok(await page.locator('[data-plugin="todo"] [data-plugin-toggle]').isChecked())
  await toggle('card:buildStats.queue').uncheck()
  await toggle('meter:storage').uncheck()
  await page.getByTestId('widget-card:buildStats.jobs').waitFor()
  await page.getByTestId('widget-meter:buildStats').waitFor()
  await page.getByTestId('widget-card:buildStats.queue').waitFor({ state: 'detached' })
  await page.getByTestId('widget-meter:storage').waitFor({ state: 'detached' })
  await page.getByTestId('settings-tab-dashboard').click()
  assert.equal(await order('plugin-meters').count(), 0)
  assert.match(await order('meter:buildStats').innerText(), /构建进度/)
  assert.match(await order('meter:storage').innerText(), /磁盘用量/)
  assert.equal(await order('card:todo.tasks').locator('input').isChecked(), false)
  await order('card:todo.tasks').locator('input').check()
  const up = order('card:todo.tasks').getByTestId('move-up')
  while (await up.isEnabled()) await up.click()
  await page.getByTestId('settings-tab-plugins').click()
  assert.ok(await toggle('card:todo.tasks').isChecked())
  await closeSettings(page)
  await page.reload()
  await home.getByText('核对首页布局').waitFor()
  await side.getByText('核对首页布局').waitFor()
  const first = () => page.getByTestId('dashboard-grid').locator('section').first().getAttribute('data-testid')
  assert.equal(await first(), 'widget-card:todo.tasks')
  assert.equal(await page.getByTestId('widget-meter:storage').count(), 0)

  // A second device may hide either surface or both without affecting this page.
  const mobile = await phonePage(t, errors, { width: 430, height: 932 }, 6000, 'zh-CN')
  await mobile.getByTestId('widget-meter:storage').waitFor()
  await mobile.getByTestId('composer-input').fill('/setting')
  await mobile.getByTestId('send').tap()
  await mobile.getByTestId('settings-tab-plugins').tap()
  const todo = mobile.locator('[data-plugin="todo"]')
  await todo.locator('[data-widget-toggle="sidebar:todo.tasks"]').tap()
  assert.ok(await todo.locator('[data-widget-toggle="card:todo.tasks"]').isChecked())
  await mobile.getByTestId('settings-tab-dashboard').tap()
  const mobileCard = mobile.locator('[data-widget="card:todo.tasks"] input')
  await mobile.locator('[data-widget="card:todo.tasks"]').scrollIntoViewIfNeeded()
  assert.ok(await mobileCard.isChecked())
  await mobileCard.tap()
  await mobile.getByTestId('settings-tab-plugins').tap()
  assert.equal(await todo.locator('[data-widget-toggle="card:todo.tasks"]').isChecked(), false)
  assert.equal(await todo.locator('[data-widget-toggle="sidebar:todo.tasks"]').isChecked(), false)
  await closeSettings(mobile)
  await mobile.reload()
  await mobile.getByTestId('widget-meter:storage').waitFor()
  assert.equal(await mobile.getByTestId('widget-card:todo.tasks').count(), 0)
  await mobile.getByTestId('show-sidebar').tap()
  assert.equal(await mobile.getByTestId('sidebar-checklists').count(), 0)
  assert.ok(await home.isVisible() && await side.isVisible())

  await send(page, '/setting')
  await page.getByTestId('settings-tab-dashboard').click()
  await wire.call('plugins.setEnabled', { id: 'todo', enabled: false })
  await order('card:todo.tasks').waitFor({ state: 'detached' })
  await order('meter:buildStats').locator('input').uncheck()
  await wire.call('plugins.setEnabled', { id: 'todo', enabled: true })
  await order('card:todo.tasks').waitFor()
  await closeSettings(page)
  await home.getByText('核对首页布局').waitFor()
  assert.equal(await first(), 'widget-card:todo.tasks')
  assert.deepEqual(errors, [])
})
