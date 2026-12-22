// Install plugins only in this suite's isolated state directory.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFile, unlink, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { browserFixture, sidebarAction, startDraft, showHome, closeSettings, holdRow, pairPage, send, sendSettled, shot, waitBeforeDeadline, Wire, installPlugins } from './helpers.mjs'

const site = browserFixture(() => installPlugins(['todo', 'code-fast']))

test('code-fast forwards only valid commands once to the same live Pi', { timeout: 30000 }, async t => {
  const root = process.env.MOGU_TEST_DIR
  const flag = join(root, 'fast-extension')
  await writeFile(flag, '', { flag: 'wx' })
  t.after(() => unlink(flag))
  const { context, page, errors } = await site.open()
  t.after(() => context.close())
  page.setDefaultTimeout(6000)
  const seed = 'start code-fast fixture'
  await sendSettled(page, seed)
  const prompts = async () => (await readFile(join(root, 'wire.jsonl'), 'utf8'))
    .split('\n').slice(0, -1).map(line => JSON.parse(line))
    .filter(r => r.kind === 'command' && r.command.type === 'prompt')
  const initial = await prompts()
  const start = initial.findIndex(r => r.command.message === seed)
  assert.ok(start >= 0)
  const received = async () => (await prompts()).slice(start).map(r => {
    assert.equal(r.pid, initial[start].pid)
    return r.command.message
  })
  const expected = [seed]
  for (const mode of ['', 'normal', 'fast', 'ultrafast']) {
    const text = mode ? '/fast ' + mode : '/fast'
    await send(page, text)
    expected.push(text)
    await waitBeforeDeadline(async () => (await received()).length >= expected.length, 5000, text)
    assert.deepEqual(await received(), expected)
  }
  await send(page, '/fast fast extra')
  await page.getByTestId('toasts').getByText('「code-fast.fast」Usage: /fast [normal|fast|ultrafast]', { exact: true }).waitFor()
  assert.deepEqual(await received(), expected)
  assert.deepEqual(errors, [])
})

/** phonePage pairs a page on a touch phone; its page errors join the test's. */
async function phonePage(t, errors, viewport, timeout, locale) {
  const phone = await site.browser.newContext({ viewport, isMobile: true, hasTouch: true, ...(locale && { locale }) })
  t.after(() => phone.close())
  const mobile = await phone.newPage()
  mobile.on('pageerror', e => errors.push(String(e)))
  mobile.setDefaultTimeout(timeout)
  await pairPage(mobile, site.base, undefined, true)
  return mobile
}

test('disabled built-in quota is read-only in both locales; Todo stays a plugin and update_plan opens generic tool details', { timeout: 45000 }, async t => {
  for (const locale of ['en-US', 'zh-CN']) {
    const { page, context, errors } = await site.open(undefined, { home: true, locale })
    t.after(() => context.close())
    page.setDefaultTimeout(8000)
    const home = page.getByTestId('widget-card:todo.tasks')
    await home.getByRole('heading', { name: 'TODO', exact: true }).waitFor()
    await sidebarAction(page, 'open-settings')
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
    await startDraft(page)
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
    const { page, context, errors } = await site.open(mobile ? { width: 320, height: 640 } : undefined, { home: true,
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
    await sidebarAction(page, 'open-settings')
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
    const button = trigger.getByRole('button', { name: /^QUOTA:/ })
    const outside = page.getByTestId('open-home')
    const popup = page.getByTestId(detail)
    await button.hover()
    await page.waitForTimeout(50)
    assert.equal(await popup.isVisible(), false, 'brief hover must not open quota details')
    await popup.getByText('38%').waitFor()
    await outside.hover()
    await popup.waitFor({ state: 'hidden' })
    await button.hover()
    await popup.waitFor()
    await button.click()
    await outside.hover()
    await page.waitForTimeout(300) // Past the unpinned leave delay.
    assert.ok(await popup.isVisible(), 'click pins quota details')
    if (trigger === card) await page.keyboard.press('Escape')
    else await outside.click()
    await popup.waitFor({ state: 'hidden' })
  }

  await sidebarAction(page, 'open-settings')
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
  await closeSettings(mobile)
  if (await mobile.getByTestId('hide-sidebar').isVisible()) await mobile.keyboard.press('Escape')
  const phoneQuota = mobile.getByTestId('widget-meter:quota').getByRole('button', { name: /^QUOTA:/ })
  const phoneDetail = mobile.getByTestId('plugin-meter-detail')
  await phoneQuota.tap()
  await phoneDetail.getByText('62%').waitFor()
  assert.ok(await phoneDetail.evaluate(el => {
    const r = el.getBoundingClientRect()
    return r.left >= 0 && r.top >= 0 && r.right <= innerWidth && r.bottom <= innerHeight && el.scrollWidth <= el.clientWidth
  }), 'quota details must fit the narrow viewport')
  await phoneQuota.tap()
  await phoneDetail.waitFor({ state: 'hidden' })
  await sidebarAction(mobile, 'open-settings')
  await mobile.getByTestId('settings-tab-usage').tap()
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

test('plugin meters are interactive card blocks on desktop and phone', { timeout: 30000 }, async t => {
  const id = 'meterDemo'
  const literal = '<svg onload="window.meterRan=1"></svg>**raw**'
  await writeFile(join(process.env.MOGU_STATE_DIR, 'plugins', id + '.lua'), `return {id="${id}", description="Build capacity", onLoad=function(m)
    m.action("inspect", function(ctx) ctx:notify("Workers available") end)
    local function capacity()
      return {
        {kind="meter", label="Workers", percent=42, on={click={label="Inspect workers", action="inspect"}}},
        {kind="text", spans={{text='${literal}', italic=true}}},
        {kind="text", spans={{text="Warm", bold=true}, {text=" "}, {text="<v2>", code=true}}}
      }
    end
    m.dashboard.register("capacity", {title="Build capacity", render=capacity})
    m.sidebar.register("capacity", {title="Build capacity", render=capacity})
  end}`, { flag: 'wx', mode: 0o600 })
  const wire = new Wire()
  await wire.connect()
  t.after(async () => {
    try { await wire.call('plugins.setEnabled', { id, enabled: false }) } finally { wire.close() }
  })
  await wire.call('plugins.setEnabled', { id, enabled: true })

  const calls = []
  const dashboard = page => page.getByTestId('widget-card:meterDemo.capacity')
  const sidebar = page => page.locator('[data-id="meterDemo.capacity"]')
  const inspect = card => card.getByRole('button', { name: 'Inspect workers', exact: true })
  const open = async mobile => {
    const client = await site.open(mobile ? { width: 320, height: 640 } : undefined, { home: true,
      isMobile: mobile, hasTouch: mobile,
      routeRPC: () => ({
        request(f) {
          if (f.method.startsWith('usage.') || f.method === 'plugins.act') calls.push(f.method)
        },
      }),
    })
    t.after(() => client.context.close())
    client.page.setDefaultTimeout(6000)
    return client
  }

  // Plugin hover popovers were removed. Only the built-in quota uses the
  // independent Dashboard/footer detail surfaces exercised above.
  for (const mobile of [false, true]) {
    const { page, errors } = await open(mobile)
    const card = dashboard(page)
    const button = inspect(card)
    await button.getByText('42%', { exact: true }).waitFor()
    assert.equal(await button.getByRole('meter', { name: 'Workers' }).getAttribute('aria-valuenow'), '42')
    const raw = card.getByText(literal, { exact: true })
    assert.equal(await raw.evaluate(el => getComputedStyle(el).fontStyle), 'italic')
    const warm = card.getByText('Warm', { exact: true })
    assert.ok(await warm.evaluate(el => Number(getComputedStyle(el).fontWeight) >= 700))
    assert.equal(await card.locator('code').innerText(), '<v2>')
    assert.equal(await card.locator('svg[onload]').count(), 0)
    assert.equal(await page.evaluate(() => window.meterRan), undefined)
    assert.ok(await card.evaluate(el => el.scrollWidth <= el.clientWidth && el.getBoundingClientRect().right <= innerWidth))
    assert.equal(await page.getByTestId('plugin-footer').count(), 0)
    if (mobile) await button.tap()
    else {
      await inspect(sidebar(page)).waitFor()
      await button.hover()
      await page.waitForTimeout(500) // Past the native quota hover delay.
      assert.equal(await page.getByTestId('plugin-meter-detail').count(), 0)
      assert.deepEqual(calls, [])
      await button.click()
    }
    await page.getByTestId('toasts').getByText('Workers available').waitFor()
    assert.deepEqual(errors, [])
  }

  const { page, errors } = await open(false)
  for (const card of [dashboard(page), sidebar(page)]) {
    await inspect(card).getByText('42%', { exact: true }).waitFor()
    assert.equal(await inspect(card).getByRole('meter', { name: 'Workers' }).getAttribute('aria-valuenow'), '42')
    assert.ok((await card.innerText()).includes(literal))
    assert.match(await card.innerText(), /Warm <v2>/)
    assert.equal(await card.locator('code').innerText(), '<v2>')
    assert.equal(await card.locator('svg[onload]').count(), 0)
  }
  await sidebarAction(page, 'open-settings')
  await page.getByTestId('settings-tab-usage').click()
  await page.getByTestId('settings-usage').locator('[data-usage-unavailable]').filter({ hasText: '--no-plan-usage' }).waitFor()
  assert.ok(await page.locator('[data-usage-toggle]').isDisabled())
  await closeSettings(page)
  assert.deepEqual(calls, ['plugins.act', 'plugins.act', 'usage.settings'])
  assert.deepEqual(errors, [])
})

test('a single plugin reload keeps the previous version on a bad edit and refreshes other clients', { timeout: 30000 }, async t => {
  const wire = new Wire()
  await wire.connect()
  const id = 'versionDemo'
  const path = join(process.env.MOGU_STATE_DIR, 'plugins', id + '.lua')
  const source = version => `return {id="versionDemo", name="Demo ${version}", version="${version}", description="Show build version", onLoad=function(m)\n` +
    '  m.command("probe", function(ctx) ctx:notify("' + version + '") end)\n' +
    '  m.sidebar.register("info",{title="Version", render=function() return {{kind="text",text="Build ' + version + '"}} end})\n' +
    'end}'
  t.after(async () => {
    try { await wire.call('plugins.setEnabled', { id, enabled: false }) } finally { wire.close() }
  })
  await writeFile(path, source('1.0'), { flag: 'wx', mode: 0o600 })
  await wire.call('plugins.setEnabled', { id, enabled: true })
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
  await writeFile(path, source('2.0'))
  await page.locator('[data-plugins-refresh]').click()
  await status.filter({ hasText: 'Reload needed' }).waitFor()
  assert.match(await p.locator('[data-file-version]').innerText(), /2\.0/)
  // A syntax error makes the whole metadata table unreadable. Break the file after discovery.
  await writeFile(path, 'return { secret_STRING_NEVER_DISPLAYED')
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

function task(panel, text, checked = false) {
  const label = checked ? 'Mark incomplete' : 'Mark complete'
  return panel.getByRole('checkbox', { name: label + ' · ' + text, checked, exact: true })
}

function remove(panel, text) {
  return panel.getByRole('button', { name: 'Delete task · ' + text, exact: true })
}

async function todoCount(panel, count) {
  await panel.locator('header').getByText(count, { exact: true }).waitFor()
  assert.equal(await panel.getByRole('meter').count(), 0)
}

test('Todo on a slow link sends exactly one check, reopen and delete across desktop and phone', { timeout: 30000 }, async t => {
  // Hold the outgoing frame, not just its response: neither client should
  // see a changed card until the real sandbox daemon receives the action.
  const calls = []
  let gate
  const client = async mobile => {
    const { page, context, errors } = await site.open(mobile ? { width: 320, height: 640 } : undefined, { home: true,
      isMobile: mobile, hasTouch: mobile,
      routeRPC: () => ({
        request(f) {
          if (f.method !== 'plugins.act') return
          calls.push({ mobile, ...f.params })
          return gate?.promise
        },
      }),
    })
    t.after(() => context.close())
    page.setDefaultTimeout(6000)
    return { page, errors, home: page.getByTestId('widget-card:todo.tasks'), input: page.getByTestId('composer-input') }
  }
  const desktop = await client(false)
  const phone = await client(true)
  const text = 'W'.repeat(180) // Maximum valid task, with no natural line breaks.
  await startDraft(desktop.page)
  await send(desktop.page, '/todo ' + text)
  await showHome(desktop.page)
  for (const { home, input, page } of [desktop, phone]) {
    const row = task(home, text)
    await row.waitFor()
    assert.equal(await row.innerText(), text)
    assert.ok(await home.evaluate(el => el.scrollWidth <= el.clientWidth && el.getBoundingClientRect().right <= innerWidth))
    assert.ok(await row.evaluate(el => el.scrollWidth <= el.clientWidth && el.scrollHeight <= el.clientHeight))
    await startDraft(page)
    await input.fill('draft ' + (home === desktop.home ? 'desktop' : 'phone'))
    await showHome(page)
  }

  async function once(client, action, expected) {
    const checked = action === 'reopen'
    const deleting = action === 'remove'
    const { home, page } = client
    const row = task(home, text, checked)
    const del = remove(home, text)
    const control = deleting ? del : row
    gate = Promise.withResolvers()
    try {
      if (client === phone) await control.tap()
      else {
        await row.hover()
        await control.click()
      }
      await waitBeforeDeadline(() => calls.length >= expected, 3000, 'plugins.act request')
      assert.equal(await row.getAttribute('aria-busy'), 'true')
      assert.ok(await row.isDisabled() && await del.isDisabled(), 'both targets must lock while pending')
      const box = await control.boundingBox()
      const x = box.x + box.width / 2, y = box.y + box.height / 2
      assert.ok(await control.evaluate((el, p) => el.contains(document.elementFromPoint(p.x, p.y)), { x, y }))
      if (client === phone) await page.touchscreen.tap(x, y)
      else await page.mouse.click(x, y)
      for (const peer of [desktop, phone]) assert.ok(await task(peer.home, text, checked).isVisible())
    } finally {
      gate.resolve()
    }
    for (const peer of [desktop, phone]) {
      if (deleting) {
        await peer.home.getByText(/No tasks/).waitFor()
        assert.equal(await peer.home.getByRole('checkbox').count(), 0)
      } else {
        await task(peer.home, text, !checked).waitFor()
        await todoCount(peer.home, checked ? '0/1' : '1/1')
      }
      await startDraft(peer.page)
      assert.equal(await peer.input.inputValue(), peer === desktop ? 'draft desktop' : 'draft phone')
      await showHome(peer.page)
    }
    assert.equal(calls.length, expected)
    const { actionId, ...request } = calls.at(-1)
    assert.ok(typeof actionId === 'string' && actionId && !['complete', 'reopen', 'remove'].includes(actionId))
    assert.deepEqual(request, { mobile: client === phone, cardId: 'todo.tasks' })
  }
  await once(desktop, 'complete', 1)
  await once(phone, 'reopen', 2)
  await once(phone, 'remove', 3)
  assert.equal(new Set(calls.map(c => c.actionId)).size, 3)
  assert.deepEqual([...desktop.errors, ...phone.errors], [])
})

test('Todo on two clients: check and reopen in the sidebar and Dashboard, preserve drafts and reload', { timeout: 45000 }, async t => {
  const sends = []
  const { page, context, errors } = await site.open(undefined, { home: true,
    locale: 'zh-CN',
    onSocket: ws => ws.on('framesent', ({ payload }) => {
      const { method, params } = JSON.parse(payload)
      if (method === 'plugins.run') sends.push([method, params.name, params.args])
      else if (method === 'session.submit') sends.push([method])
    }),
  })
  t.after(() => context.close())
  page.setDefaultTimeout(8000)
  const home = page.getByTestId('widget-card:todo.tasks')
  const side = page.getByTestId('sidebar-checklists')
  const a = 'Find the input', b = 'Bind **Escape** <kbd>', c = 'Check the change'
  const progress = async (panel, count) => {
    const header = panel.locator('header')
    await todoCount(panel, count)
    assert.equal(await header.getByRole('heading').innerText(), 'TODO')
    assert.match(await header.innerText(), /☑/)
    const titleBox = await header.getByRole('heading').boundingBox()
    const countBox = await header.getByText(count, { exact: true }).boundingBox()
    assert.ok(titleBox && countBox && countBox.x > titleBox.x + titleBox.width)
    assert.equal(await panel.getByTestId('plugin-action').count(), 0)
    assert.equal(await panel.getByRole('checkbox').count(), Number(count.split('/')[1]))
  }
  await home.getByText(/No tasks/).waitFor()
  assert.equal(await home.locator('code').innerText(), '/todo <task>')
  // Keep layout regressions independently visible without stopping the multi-client journey.
  await t.test('empty checklist starts at 0/0', () => progress(home, '0/0'))
  const input = page.getByTestId('composer-input')
  const ready = () => waitBeforeDeadline(() => input.evaluate(el =>
    el.value === '/todo ' && el.selectionStart === el.value.length && el.selectionEnd === el.value.length &&
    document.activeElement === el), 5000, 'focused /todo prefix with caret after the space')
  await startDraft(page)
  await send(page, '/todo')
  await ready()
  for (const text of [a, b, c]) {
    await page.keyboard.type(text)
    await page.keyboard.press('Enter')
    await task(side, text).waitFor()
    await ready()
  }
  await showHome(page)
  for (const text of [a, b, c]) await task(home, text).waitFor()
  assert.deepEqual(sends, ['', a, b, c].map(args => ['plugins.run', 'todo.todo', args]))
  await task(side, c).waitFor()
  await progress(home, '0/3')
  await task(side, b).press('Space')
  await task(side, b, true).waitFor()
  await waitBeforeDeadline(async () => task(side, b, true).evaluate(el => el === document.activeElement), 4000, 'keyboard focus after a toggle')
  await page.keyboard.press('Space')
  await task(side, b, false).waitFor()
  await progress(home, '0/3')
  const fold = side.getByRole('button', { name: /TODO.*0\/3/ })
  await fold.click()
  assert.equal(await fold.getAttribute('aria-expanded'), 'false')
  assert.equal(await task(side, a).isVisible(), false)
  await fold.click()
  await task(side, a).waitFor()
  assert.doesNotMatch(await side.innerText(), /#\d|Done/)
  await home.scrollIntoViewIfNeeded()
  await startDraft(page)
  await input.fill('草稿留在桌面端')
  await showHome(page)

  const mobile = await phonePage(t, errors, { width: 390, height: 844 }, 8000, 'zh-CN')
  const phoneHome = mobile.getByTestId('widget-card:todo.tasks')
  const drawer = mobile.getByTestId('sidebar-checklists')
  await task(phoneHome, b).scrollIntoViewIfNeeded()
  const phoneDelete = remove(phoneHome, b)
  const target = await phoneDelete.boundingBox()
  const icon = await phoneDelete.locator('svg').boundingBox()
  const header = await phoneHome.locator('header').boundingBox()
  assert.ok(target && target.width >= 44 && target.height >= 44)
  await t.test('phone delete icon aligns with the header count', () => {
    assert.ok(icon && header && Math.abs(icon.x + icon.width - header.x - header.width) < 1,
      'delete icon right ' + (icon.x + icon.width) + ' vs header right ' + (header.x + header.width))
  })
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
  await startDraft(page)
  assert.equal(await input.inputValue(), '草稿留在桌面端')
  await showHome(page)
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
    assert.equal(await list.getByTestId('sidebar-checklists').getByRole('meter').count(), 0)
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
  await startDraft(page)
  assert.equal(await input.inputValue(), '草稿留在桌面端')
  await showHome(page)
  await mobile.keyboard.press('Escape')
  await mobile.getByTestId('show-sidebar').waitFor()
  await phoneHome.scrollIntoViewIfNeeded()
  await task(phoneHome, c).tap({ trial: true })
  await progress(phoneHome, '2/3')
  const phoneInput = mobile.getByTestId('composer-input')
  const draft = '保留手机草稿'
  await startDraft(mobile)
  await phoneInput.fill(draft)
  await showHome(mobile)
  await startDraft(page)
  await send(page, '/reload')
  await page.getByText(/mogud 配置和插件已重载|mogud config and plugins reloaded/).waitFor()
  await showHome(page)
  await page.reload()
  await task(home, a, true).waitFor()
  await task(side, b, true).waitFor()
  await task(side, c).waitFor()
  await progress(home, '2/3')
  await startDraft(page)
  await send(page, '/todo_clear completed')
  await waitBeforeDeadline(async () => (await input.inputValue()) === '/todo_clear completed', 5000, 'restore invalid command')
  await showHome(page)
  await progress(home, '2/3')
  await startDraft(page)
  await send(page, '/todo_clear done')
  await showHome(page)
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
  await startDraft(page)
  await send(page, '/todo_clear done')
  await page.getByTestId('toasts').getByRole('status').filter({ hasText: 'No completed tasks' }).waitFor()
  await showHome(page)
  await progress(home, '0/1')
  await task(side, c).click()
  await progress(home, '1/1')
  await startDraft(page)
  await send(page, '/todo_clear')
  await showHome(page)
  await home.getByText(/No tasks/).waitFor()
  await side.waitFor({ state: 'detached' })
  await t.test('cleared checklist returns to 0/0', () => progress(home, '0/0'))
  await phoneHome.getByText(/No tasks/).waitFor()
  await startDraft(mobile)
  assert.equal(await phoneInput.inputValue(), draft)
  await showHome(mobile)
  assert.equal(await mobile.locator('[data-role="user"]').count(), 0)

  // At phone width every task stays reachable, including after scrolling.
  await mobile.getByTestId('show-sidebar').tap()
  await startDraft(page)
  for (let id = 1; id <= 8; id++) {
    await send(page, '/todo Task ' + id)
    await task(side, 'Task ' + id).waitFor()
  }
  await showHome(page)
  for (let id = 1; id <= 8; id++) await task(home, 'Task ' + id).waitFor()
  await startDraft(mobile)
  assert.equal(await phoneInput.inputValue(), draft)
  await mobile.getByTestId('show-sidebar').click()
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
  const rightGap = button => button.evaluate(el => el.parentElement.getBoundingClientRect().right - el.getBoundingClientRect().right)
  const checkedTask = task(drawer, 'Task 8', true)
  await holdRow(mobile, checkedTask)
  const menuDelete = mobile.getByRole('menuitem', { name: 'Delete task', exact: true })
  await menuDelete.waitFor({ timeout: 3000 })
  assert.ok(await checkedTask.isVisible())
  await menuDelete.tap()
  await progress(home, '0/7')
  await task(side, 'Task 8', true).waitFor({ state: 'detached' })
  await task(drawer, 'Task 7').waitFor()
  await task(home, 'Task 1').click()
  await task(side, 'Task 1', true).waitFor()
  await progress(home, '1/7')
  await startDraft(page)
  await input.fill('删除不影响草稿')
  await showHome(page)
  for (const [panel, name, checked, count] of [[side, 'Task 1', true, '0/6'], [home, 'Task 2', false, '0/5']]) {
    const row = task(panel, name, checked)
    const del = remove(panel, name)
    await page.getByTestId('open-home').focus()
    await page.mouse.move(1, 1)
    await row.scrollIntoViewIfNeeded()
    const before = await row.boundingBox()
    const actions = panel === side ? del.locator('..') : del
    assert.equal(await actions.evaluate(el => getComputedStyle(el).opacity), '0')
    assert.equal(await del.evaluate(el => getComputedStyle(el).pointerEvents), 'none')
    await row.hover()
    assert.equal(await actions.evaluate(el => getComputedStyle(el).opacity), '1')
    assert.equal(await del.getAttribute('aria-label'), 'Delete task · ' + name)
    const after = await row.boundingBox()
    const cross = await del.boundingBox()
    assert.ok(before && after && cross && before.width === after.width && before.height === after.height)
    if (panel === side) {
      assert.equal(cross.x + cross.width, after.x + after.width - 4)
      assert.equal(cross.width, 24)
      assert.equal(cross.height, 24)
      assert.equal((await del.locator('svg').boundingBox()).width, 15)
    } else assert.ok(cross.x >= after.x + after.width - 1)
    await t.test((panel === side ? 'Sidebar' : 'Dashboard') + ' leaves 4px outside delete', async () => {
      assert.equal(await rightGap(del), 4)
      const padding = { x: cross.x + cross.width + 2, y: cross.y + cross.height / 2 }
      assert.ok(await del.evaluate((el, p) => {
        const hit = document.elementFromPoint(p.x, p.y)
        return el.parentElement.contains(hit) && !el.contains(hit)
      }, padding))
    })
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
      await target.getByRole('checkbox').filter({ hasText: name }).waitFor({ state: 'detached' })
    }
    await startDraft(page)
    assert.equal(await input.inputValue(), '删除不影响草稿')
    await showHome(page)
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
  await waitBeforeDeadline(() => task(home, 'Task 4').evaluate(el => el === document.activeElement), 4000, 'focus next task after keyboard deletion')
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
      m.dashboard.register("queue",{title="构建队列",render=function() return {{kind="text",text="Queued"}} end})
      m.dashboard.register("jobs",{title="构建结果",render=function() return {{kind="text",text="Passed"}} end})` : ''
    const description = id === 'buildStats' ? '查看构建进度、队列和运行结果' : '查看工作区磁盘使用率'
    await writeFile(join(dir, id + '.lua'), `return {id="${id}", description="${description}", onLoad=function(m)
      m.dashboard.register("usage",{title="${title}", render=function() return {{kind="meter",label="Total",percent=54}} end})
      ${cards}
    end}`, { flag: 'wx', mode: 0o600 })
    await wire.call('plugins.setEnabled', { id, enabled: true })
  }
  const { page, context, errors } = await site.open(undefined, { home: true, locale: 'zh-CN' })
  t.after(() => context.close())
  page.setDefaultTimeout(6000)
  const home = page.getByTestId('widget-card:todo.tasks')
  const side = page.getByTestId('sidebar-checklists')
  const toggle = id => page.locator(`[data-widget-toggle="${id}"]`)
  const order = id => page.locator(`[data-widget="${id}"]`)
  await home.getByText(/No tasks/).waitFor()
  await sidebarAction(page, 'open-settings')
  await page.getByTestId('settings-tab-plugins').click()
  // The empty sidebar has no rows yet, but its switch is already available.
  await toggle('sidebar:todo.tasks').uncheck()
  assert.ok(await toggle('card:todo.tasks').isChecked())
  await closeSettings(page)
  await startDraft(page)
  await send(page, '/todo 核对首页布局')
  await showHome(page)
  await home.getByText('核对首页布局').waitFor()
  assert.equal(await side.count(), 0)
  await sidebarAction(page, 'open-settings')
  await page.getByTestId('settings-tab-plugins').click()
  await toggle('card:todo.tasks').uncheck()
  await toggle('sidebar:todo.tasks').check()
  await side.getByText('核对首页布局').waitFor()
  await home.waitFor({ state: 'detached' })
  assert.ok(await page.locator('[data-plugin="todo"] [data-plugin-toggle]').isChecked())
  await toggle('card:buildStats.queue').uncheck()
  await toggle('card:storage.usage').uncheck()
  await page.getByTestId('widget-card:buildStats.jobs').waitFor()
  await page.getByTestId('widget-card:buildStats.usage').getByRole('meter', { name: 'Total' }).waitFor()
  await page.getByTestId('widget-card:buildStats.queue').waitFor({ state: 'detached' })
  await page.getByTestId('widget-card:storage.usage').waitFor({ state: 'detached' })
  await page.getByTestId('settings-tab-dashboard').click()
  assert.equal(await order('plugin-meters').count(), 0)
  assert.match(await order('card:buildStats.usage').innerText(), /构建进度/)
  assert.match(await order('card:storage.usage').innerText(), /磁盘用量/)
  assert.equal(await order('card:todo.tasks').locator('input').isChecked(), false)
  await order('card:todo.tasks').locator('input').check()
  const up = order('card:todo.tasks').getByTestId('move-up')
  for (let i = await page.locator('[data-widget]').count(); i > 0 && await up.isEnabled(); i--) await up.click()
  assert.ok(await up.isDisabled())
  await page.getByTestId('settings-tab-plugins').click()
  assert.ok(await toggle('card:todo.tasks').isChecked())
  await closeSettings(page)
  await page.reload()
  await home.getByText('核对首页布局').waitFor()
  await side.getByText('核对首页布局').waitFor()
  const first = () => page.getByTestId('dashboard-grid').locator('section').first().getAttribute('data-testid')
  assert.equal(await first(), 'widget-card:todo.tasks')
  assert.equal(await page.getByTestId('widget-card:storage.usage').count(), 0)

  // A second device may hide either surface or both without affecting this page.
  const mobile = await phonePage(t, errors, { width: 430, height: 932 }, 6000, 'zh-CN')
  await mobile.getByTestId('widget-card:storage.usage').waitFor()
  await sidebarAction(mobile, 'open-settings')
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
  if (await mobile.getByTestId('hide-sidebar').isVisible()) await mobile.keyboard.press('Escape')
  await mobile.reload()
  await mobile.getByTestId('widget-card:storage.usage').waitFor()
  assert.equal(await mobile.getByTestId('widget-card:todo.tasks').count(), 0)
  await mobile.getByTestId('show-sidebar').tap()
  assert.equal(await mobile.getByTestId('sidebar-checklists').count(), 0)
  assert.ok(await home.isVisible() && await side.isVisible())

  await sidebarAction(page, 'open-settings')
  await page.getByTestId('settings-tab-dashboard').click()
  await wire.call('plugins.setEnabled', { id: 'todo', enabled: false })
  await order('card:todo.tasks').waitFor({ state: 'detached' })
  await order('card:buildStats.usage').locator('input').uncheck()
  await wire.call('plugins.setEnabled', { id: 'todo', enabled: true })
  await order('card:todo.tasks').waitFor()
  await closeSettings(page)
  await home.getByText('核对首页布局').waitFor()
  assert.equal(await first(), 'widget-card:todo.tasks')
  assert.deepEqual(errors, [])
})
