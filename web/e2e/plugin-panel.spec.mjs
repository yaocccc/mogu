import { test } from 'node:test'
import assert from 'node:assert/strict'
import { mkdir, unlink, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { browserFixture, send, shot, Wire } from './helpers.mjs'

const site = browserFixture()
const tools = [
  { name: 'grep', value: 'Def ≈59', description: 'Search file contents for a pattern and show matching lines.',
    definition: 'Recorded definition: ≈59 tokens', blocks: 'Blocks: 2\nEst. tokens: 29', errors: 'Errors: 1\nRunning: 0' },
  { name: 'read', value: 'Def ≈41', description: 'Read the contents of a file.',
    definition: 'Recorded definition: ≈41 tokens', blocks: 'Blocks: 1\nEst. tokens: 12', errors: 'Errors: 0\nRunning: 0' },
  { name: 'write', value: 'Def ≈54', description: 'Create a file or replace its contents.',
    definition: 'Recorded definition: ≈54 tokens', unused: 'No observed tool blocks.' },
]
const toolsTab = `Tools (${tools.length})`

const rows = tools.map(({ name, value, description, definition, blocks, errors, unused }) => ({
  spans: [{ text: name }], meta: [{ text: value }],
  blocks: [description, definition, blocks, errors, unused].filter(Boolean).map(text => ({ kind: 'text', text })),
}))
const report = {
  title: 'Report', container: 'modal', blocks: [{ kind: 'tabs', tabs: [
    { key: 'summary', title: 'Overview', blocks: [{ kind: 'meter', label: 'Progress', percent: 34 }] },
    { key: 'tools', title: toolsTab, blocks: [{ kind: 'heading', text: 'Est. tokens' }, { kind: 'list', rows }] },
    { key: 'history', title: 'History', blocks: [{ kind: 'table', table: [['Tool', 'Errors'], ['grep', '1']] }] },
  ] }],
}

function routeRPC() {
  let info
  return {
    request(f) {
      if (f.method === 'daemon.info') info = f.id
      if (f.method === 'plugins.run' && f.params.name === 'demo.report') return { id: f.id, result: { open: report } }
    },
    response(f) {
      if (f.id === info && f.result) {
        f.result.pluginCommands = ['demo.report']
        return f
      }
    },
  }
}

for (const mobile of [false, true]) {
  const device = mobile ? 'mobile' : 'desktop'
  test(`plugin panel navigation, search and focus on ${device}`, async t => {
    const { page, context, errors } = await site.open(mobile ? { width: 390, height: 844 } : { width: 1440, height: 900 },
      { isMobile: mobile, hasTouch: mobile, locale: 'en-US', routeRPC })
    t.after(() => context.close())
    page.setDefaultTimeout(10000)
    const activate = locator => mobile ? locator.tap() : locator.click()
    async function submit(text) {
      if (!mobile) return send(page, text)
      await page.getByTestId('composer-input').fill(text)
      await page.getByTestId('send').tap()
    }

    await page.getByTestId('empty-session').waitFor()
    await submit('Review the current project')
    await page.getByText('Fixture prompt completed').first().waitFor()
    await page.getByTestId('stop').waitFor({ state: 'hidden' })
    const panel = page.getByTestId('plugin-panel').getByRole('dialog', { name: 'Report', exact: true })
    const focused = locator => locator.evaluate(el => el === document.activeElement)
    const header = page.getByTestId('header-ctx')
    await header.waitFor()
    assert.equal(await header.evaluate(el => getComputedStyle(el).cursor), 'pointer')
    const draft = page.getByTestId('composer-input')
    await draft.fill('Unsent draft')
    await activate(header)
    assert.equal(await page.getByRole('dialog').count(), 0)
    assert.equal(await draft.inputValue(), 'Unsent draft')
    await submit('/report')

    const list = panel.getByRole('tabpanel')
    const search = list.getByRole('searchbox', { name: 'Search items' })
    const clear = list.getByRole('button', { name: 'Clear search' })
    const detail = panel.getByRole('article')
    const items = list.getByRole('list').getByRole('button')
    const back = panel.getByRole('button', { name: 'Back', exact: true })
    const shows = async (locator, text) => assert.equal(await locator.getByText(text, { exact: true }).count(), 1, text)
    const prefix = 'plugin-panel-' + device
    await panel.waitFor()
    const tabs = await panel.getByRole('tab').allInnerTexts()
    assert.deepEqual(tabs.map(s => s.trim()), ['Overview', toolsTab, 'History'])
    await panel.getByRole('tab', { name: 'Overview', selected: true }).waitFor()
    const meter = list.getByRole('meter', { name: 'Progress' })
    assert.equal(await meter.getAttribute('aria-valuemin'), '0')
    assert.equal(await meter.getAttribute('aria-valuemax'), '100')
    assert.equal(await meter.getAttribute('aria-valuenow'), '34')
    assert.ok(await list.evaluate(el => el.scrollWidth <= el.clientWidth))
    assert.equal(await search.count(), 0)
    assert.equal(await detail.count(), 0)
    const overview = await list.boundingBox()
    await shot(page, prefix + '-overview')

    await activate(panel.getByRole('tab', { name: 'History', exact: true }))
    await shows(list, 'grep')
    assert.ok(await list.evaluate(el => el.scrollWidth <= el.clientWidth))
    assert.equal(await search.count(), 0)
    await shot(page, prefix + '-history')

    await activate(panel.getByRole('tab', { name: toolsTab }))
    assert.equal(await items.count(), tools.length)
    await shows(list, 'Est. tokens')
    for (const [i, tool] of tools.entries()) {
      await shows(items.nth(i), tool.name)
      await shows(items.nth(i), tool.value)
    }
    const [tool] = tools
    if (mobile) {
      assert.equal(await detail.count(), 0)
      assert.ok((await items.first().boundingBox()).height >= 44)
    } else {
      await shows(detail, tool.description)
      await shows(detail, tool.errors)
      const left = await list.boundingBox()
      const right = await detail.boundingBox()
      assert.ok(left.x + left.width <= right.x && left.y === right.y)
      assert.ok(overview.width > right.width)
      assert.equal(await items.first().getAttribute('aria-current'), 'true')
    }
    await shot(page, prefix + '-tools')
    if (mobile) {
      await activate(items.first())
      await list.waitFor({ state: 'hidden' })
      await panel.getByText(`1 / ${tools.length}`, { exact: true }).waitFor()
    } else {
      await page.keyboard.press('ArrowDown')
      assert.ok(await focused(items.first()))
      await page.keyboard.press('ArrowDown')
      await shows(detail, tools[1].blocks)
      assert.ok(await focused(items.nth(1)))
      await activate(items.first())
      assert.ok(await focused(items.first()))
      await page.keyboard.press('ArrowRight')
      assert.ok(await focused(detail))
      assert.ok(await list.isVisible())
    }
    await shows(detail, tool.description)
    await shows(detail, tool.definition)
    await shows(detail, tool.blocks)
    await shows(detail, tool.errors)
    assert.equal(await detail.getByRole('table').count(), 0)
    assert.ok(await detail.evaluate(el => el.scrollWidth <= el.clientWidth))
    await shot(page, prefix + '-tool-detail')

    if (mobile) await activate(back)
    else await page.keyboard.press('Escape')
    await list.waitFor()
    assert.ok(await focused(items.first()))
    assert.equal(await items.first().getAttribute('aria-current'), 'true')
    const composer = page.getByTestId('composer-input')
    const before = await composer.inputValue()
    // Searches detail text too: only grep has an error.
    if (mobile) {
      assert.ok((await search.boundingBox()).height >= 44)
      await search.tap()
      await search.fill('errors: 1')
      assert.ok((await clear.boundingBox()).height >= 44)
    } else {
      await page.keyboard.press('/')
      assert.ok(await focused(search))
      await page.keyboard.type('errors: 1')
    }
    assert.equal(await items.count(), 1)
    await shows(items, tool.name)
    assert.equal(await list.getByRole('status').innerText(), `1 / ${tools.length}`)
    if (mobile) assert.equal(await detail.count(), 0)
    else await shows(detail, tool.errors)
    await shot(page, prefix + '-search')
    if (mobile) {
      await items.first().tap()
      await list.waitFor({ state: 'hidden' })
      await panel.getByText('1 / 1', { exact: true }).waitFor()
    } else {
      await page.keyboard.press('ArrowDown')
      assert.ok(await focused(items.first()))
      await page.keyboard.press('Enter')
      assert.ok(await focused(detail))
    }
    await shows(detail, tool.errors)
    if (mobile) await back.tap()
    else await page.keyboard.press('Escape')
    assert.ok(await focused(items.first()))
    assert.equal(await search.inputValue(), 'errors: 1')
    if (mobile) await clear.tap()
    else await page.keyboard.press('Escape')
    assert.ok(await focused(search))
    assert.equal(await search.inputValue(), '')
    assert.equal(await items.count(), tools.length)
    // Backend descriptions are searchable; write was declared but never called.
    const [, , unused] = tools
    if (mobile) await search.fill('replace its contents')
    else await page.keyboard.type('replace its contents')
    assert.equal(await items.count(), 1)
    await shows(items, unused.name)
    await shows(items, unused.value)
    assert.equal(await list.getByRole('status').innerText(), `1 / ${tools.length}`)
    if (mobile) {
      await items.first().tap()
      await list.waitFor({ state: 'hidden' })
    }
    await shows(detail, unused.description)
    await shows(detail, unused.definition)
    await shows(detail, unused.unused)
    assert.equal(await detail.getByText(/^(Blocks|Errors):/).count(), 0)
    assert.ok(await detail.evaluate(el => el.scrollWidth <= el.clientWidth))
    await shot(page, prefix + '-search-description')
    if (mobile) {
      await back.tap()
      await list.waitFor()
      await clear.tap()
    } else {
      await page.keyboard.press('Escape')
    }
    assert.ok(await focused(search))
    assert.equal(await search.inputValue(), '')
    if (mobile) await search.fill('[no such tool]')
    else await page.keyboard.type('[no such tool]')
    await list.getByText('No matches', { exact: true }).waitFor()
    assert.equal(await items.count(), 0)
    assert.equal(await detail.count(), 0)
    assert.equal(await composer.inputValue(), before)

    // Switching tabs resets the search.
    for (const name of ['Overview', 'History', toolsTab]) {
      await activate(panel.getByRole('tab', { name, exact: true }))
      await panel.getByRole('tab', { name, selected: true }).waitFor()
    }
    assert.equal(await search.inputValue(), '')
    if (!mobile) {
      await page.keyboard.press('ArrowDown')
      await page.keyboard.press('ArrowDown')
      await shows(detail, tools[1].errors)
    }
    await page.keyboard.press('Escape')
    await panel.waitFor({ state: 'detached' })
    assert.ok(await focused(composer), 'closing the slash command returns focus to the composer')
    assert.deepEqual(errors, [])
  })
}

test('a single plugin reload keeps the previous version on a bad edit and refreshes other clients', { timeout: 30000 }, async t => {
  const wire = new Wire()
  await wire.connect()
  const id = 'versionDemo'
  const dir = join(process.env.MOGU_STATE_DIR, 'plugins')
  const path = join(dir, id + '.lua')
  const source = version => `return {id="versionDemo", name="Demo ${version}", version="${version}", description="Show build version", onLoad=function(m)\n` +
    '  m.command("probe", function(ctx) ctx:notify("' + version + '") end)\n' +
    'end}'
  t.after(async () => {
    try { await wire.call('plugins.setEnabled', { id, enabled: false }) } finally {
      wire.close()
      await unlink(path).catch(() => {})
    }
  })
  await mkdir(dir, { recursive: true, mode: 0o700 })
  await writeFile(path, source('1.0'), { flag: 'wx', mode: 0o600 })
  await wire.call('plugins.setEnabled', { id, enabled: true })
  const { page, context, errors } = await site.open(undefined, { locale: 'en-US' })
  t.after(() => context.close())
  page.setDefaultTimeout(6500)
  const peer = await site.open(undefined, { locale: 'zh-CN' })
  t.after(() => peer.context.close())
  peer.page.setDefaultTimeout(6500)
  await send(peer.page, '/setting')
  await peer.page.getByTestId('settings-tab-plugins').click()
  const peerPlugin = peer.page.locator('[data-plugin="versionDemo"]')
  await peerPlugin.locator('[data-running-version]').filter({ hasText: '1.0' }).waitFor({ timeout: 6500 })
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
  await peerPlugin.locator('[data-running-version]').filter({ hasText: '2.0' }).waitFor({ timeout: 6500 })
  assert.deepEqual([...errors, ...peer.errors], [])
})
