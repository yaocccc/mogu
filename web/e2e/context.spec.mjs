import { test } from 'node:test'
import assert from 'node:assert/strict'
import { writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { browserFixture, installPlugins, send, shot, waitBeforeDeadline, Wire } from './helpers.mjs'

// Pi itself has no context extension here: tests/fake_rpc.py replays this turn.
const prompt = 'Review the current project'
// Expected rows and values match internal/daemon/plugin_panel_wire_test.go.
const tools = [
  { name: 'grep', value: 'Def ≈59', description: 'Search file contents for a pattern and show matching lines.',
    definition: 'Recorded definition: ≈59 tokens', blocks: 'Blocks: 2\nEst. tokens: 29', errors: 'Errors: 1\nRunning: 0' },
  { name: 'read', value: 'Def ≈41', description: 'Read the contents of a file.',
    definition: 'Recorded definition: ≈41 tokens', blocks: 'Blocks: 1\nEst. tokens: 12', errors: 'Errors: 0\nRunning: 0' },
  { name: 'write', value: 'Def ≈54', description: 'Create a file or replace its contents.',
    definition: 'Recorded definition: ≈54 tokens', unused: 'No observed tool blocks.' },
]
const toolsTab = `Tools (${tools.length})`
// Session content and recorded context the panel may count but never show.
const secrets = [prompt, 'Fixture prompt', 'project layout', 'inspect the project', 'search-main',
  'README.md', 'src/main.go', 'Directory not found', 'Run the test', 'TODO', 'SYSTEM_PRIVATE',
  'INSTRUCTIONS_PRIVATE', 'SKILL_PRIVATE', 'PATH_PRIVATE', 'SCHEMA_PRIVATE', 'AGENTS.md',
  'Unavailable: system prompt']
const site = browserFixture(() => installPlugins(['context']))

for (const mobile of [false, true]) {
  const device = mobile ? 'mobile' : 'desktop'
  test(`/context shows recorded context, tool definitions and history estimates on ${device}`, async t => {
    const { context, page, errors } = await site.open(
      mobile ? { width: 390, height: 844 } : { width: 1440, height: 900 },
      { isMobile: mobile, hasTouch: mobile, locale: 'en-US' },
    )
    t.after(() => context.close())
    page.setDefaultTimeout(10000)
    const activate = locator => mobile ? locator.tap() : locator.click()
    async function submit(text) {
      if (!mobile) return send(page, text)
      await page.getByTestId('composer-input').fill(text)
      await page.getByTestId('send').tap()
    }

    await page.getByTestId('empty-session').waitFor()
    await submit(prompt)
    await page.getByText('Fixture prompt completed').first().waitFor()
    await page.getByTestId('stop').waitFor({ state: 'hidden' })
    const panel = page.getByTestId('plugin-panel').getByRole('dialog', { name: 'Context', exact: true })
    const focused = locator => locator.evaluate(el => el === document.activeElement)
    const header = page.getByTestId('header-ctx')
    await header.waitFor()
    assert.equal(await header.evaluate(el => getComputedStyle(el).cursor), 'pointer')
    const draft = page.getByTestId('composer-input')
    await draft.fill('Unsent draft')
    await activate(header)
    await panel.getByRole('tab', { name: 'Overview', selected: true }).waitFor()
    await panel.getByText('43,520 / 128,000 tokens').waitFor()
    const headerOverview = await panel.innerText()
    await activate(panel.getByRole('button', { name: 'Close' }))
    await panel.waitFor({ state: 'detached' })
    assert.ok(await focused(header), 'close returns focus to the usage button')
    assert.equal(await draft.inputValue(), 'Unsent draft')
    await submit('/context')

    const list = panel.getByRole('tabpanel')
    const search = list.getByRole('searchbox', { name: 'Search items' })
    const clear = list.getByRole('button', { name: 'Clear search' })
    const detail = panel.getByRole('article')
    const items = list.getByRole('list').getByRole('button')
    const back = panel.getByRole('button', { name: 'Back', exact: true })
    const shows = async (locator, text) => assert.equal(await locator.getByText(text, { exact: true }).count(), 1, text)
    const prefix = mobile ? 'context-mobile' : 'context'
    const unavailable = page.getByText(/Select a session to inspect|Session context unavailable/)
    await panel.or(unavailable).first().waitFor()
    if (await unavailable.isVisible()) assert.fail(await unavailable.innerText())
    if (mobile) {
      assert.ok(await list.evaluate(el => el.scrollWidth <= el.clientWidth))
      await shot(page, prefix + '-overview')
      await activate(panel.getByRole('tab', { name: 'History', exact: true }))
      assert.ok(await list.evaluate(el => el.scrollWidth <= el.clientWidth))
      await activate(panel.getByRole('tab', { name: toolsTab }))
      assert.equal(await items.count(), tools.length)
      assert.equal(await detail.count(), 0)
      assert.ok((await items.first().boundingBox()).height >= 44)
      await shot(page, prefix + '-tools')
      await activate(items.first())
      await list.waitFor({ state: 'hidden' })
      await panel.getByText(`1 / ${tools.length}`, { exact: true }).waitFor()
      await shows(detail, tools[0].description)
      assert.ok(await detail.evaluate(el => el.scrollWidth <= el.clientWidth))
      await shot(page, prefix + '-tool-detail')
      await activate(back)
      await list.waitFor()
      assert.ok((await search.boundingBox()).height >= 44)
      await search.tap()
      await search.fill('errors: 1')
      assert.ok((await clear.boundingBox()).height >= 44)
      assert.equal(await items.count(), 1)
      await items.first().tap()
      await list.waitFor({ state: 'hidden' })
      await panel.getByText('1 / 1', { exact: true }).waitFor()
      await back.tap()
      await clear.tap()
      assert.equal(await items.count(), tools.length)
      await activate(panel.getByRole('button', { name: 'Close' }))
      await panel.waitFor({ state: 'detached' })
      assert.deepEqual(errors, [])
      return
    }
    const tabs = await panel.getByRole('tab').allInnerTexts()
    assert.deepEqual(tabs.map(s => s.trim()), ['Overview', toolsTab, 'History'])
    await panel.getByRole('tab', { name: 'Overview', selected: true }).waitFor()
    await list.getByText('43,520 / 128,000 tokens').waitFor()
    assert.equal(await panel.innerText(), headerOverview, 'header and slash command open the same view')
    const meter = list.getByRole('meter', { name: '43,520 / 128,000 tokens' })
    assert.equal(await meter.getAttribute('aria-valuemin'), '0')
    assert.equal(await meter.getAttribute('aria-valuemax'), '100')
    assert.equal(await meter.getAttribute('aria-valuenow'), '34')
    assert.deepEqual(await list.getByRole('heading').allInnerTexts(),
      ['Session context · pi · live · fixture-model', 'Recorded context estimates'])
    const table = () => list.getByRole('table').locator('tr').evaluateAll(rows => rows.map(row => Array.from(row.cells, cell => cell.innerText)))
    assert.deepEqual(await table(), [
      ['Category', 'Est. tokens', 'Share'],
      ['System prompt', '11', '4%'],
      ['Instructions', '18', '6.6%'],
      ['Skills', '15', '5.5%'],
      ['Tool definitions', '154', '56.6%'],
      ['User', '7', '2.6%'],
      ['Assistant', '13', '4.8%'],
      ['Thinking', '8', '2.9%'],
      ['Tool calls', '26', '9.6%'],
      ['Tool output', '20', '7.4%'],
      ['Total', '272', '100%'],
    ])
    await shows(list, 'Shares use the recorded total, not window usage or live input.')
    assert.ok(await list.evaluate(el => el.scrollWidth <= el.clientWidth))
    assert.equal(await search.count(), 0)
    assert.equal(await detail.count(), 0)
    const overview = await list.boundingBox()
    await shot(page, prefix + '-overview')

    await activate(panel.getByRole('tab', { name: 'History', exact: true }))
    assert.deepEqual(await list.getByRole('heading').allInnerTexts(),
      ['Mogu history estimates', 'Cumulative session cache · tokens'])
    assert.deepEqual(await table(), [
      ['Category', 'Blocks', 'Est. tokens', 'Share'],
      ['User', '1', '7', '10.1%'],
      ['Assistant', '2', '13', '18.8%'],
      ['Thinking', '1', '8', '11.6%'],
      ['Tools', '3', '41', '59.4%'],
      ['Total', '7', '69', '100%'],
    ])
    await shows(list, 'Across pages, not model input. A block can pair a call and result. Shares use history estimates.')
    await shows(list, 'Cache read: 21,504')
    await shows(list, 'Cache write: 1,024')
    await shows(list, 'May include other branches. Not added to context usage.')
    assert.equal(await list.getByText('Unavailable:').count(), 0)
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

    // Switching tabs resets the search; no tab exposes session content or paths.
    const seen = []
    for (const name of ['Overview', 'History', toolsTab]) {
      await activate(panel.getByRole('tab', { name, exact: true }))
      await panel.getByRole('tab', { name, selected: true }).waitFor()
      seen.push(await panel.innerText())
    }
    assert.equal(await search.inputValue(), '')
    if (!mobile) {
      await page.keyboard.press('ArrowDown')
      await page.keyboard.press('ArrowDown')
      await shows(detail, tools[1].errors)
      seen.push(await panel.innerText())
    }
    assert.ok(seen[0].includes('Skills'), 'Skills category is public')
    for (const secret of [...secrets, process.env.MOGU_E2E]) {
      assert.ok(seen.every(text => !text.includes(secret)), secret)
    }
    await page.keyboard.press('Escape')
    await panel.waitFor({ state: 'detached' })
    assert.ok(await focused(composer), 'closing the slash command returns focus to the composer')
    assert.deepEqual(errors, [])
  })
}

test('header.ctx_stat follows a different binding once, then falls back on failure and removal', async t => {
  const id = 'usageProbe'
  const long = 'unbroken'.repeat(48)
  await writeFile(join(process.env.MOGU_STATE_DIR, 'plugins', id + '.lua'), `return {
    id="${id}", description="Usage probe", onLoad=function(m)
      local calls = 0
      m.command("inspect", function(ctx)
        calls = calls + 1
        if calls > 1 then error("fixture failure") end
        ctx:open({kind="modal", title="Usage probe", blocks={
          {kind="table", table={{"Source", "Reading"}, {"Window", "${long}"}}}
        }})
      end)
      m.bind("header.ctx_stat", {command="inspect"})
    end
  }`, { flag: 'wx', mode: 0o600 })
  const wire = new Wire()
  await wire.connect()
  t.after(() => wire.close())
  await wire.call('plugins.setEnabled', { id: 'context', enabled: false })
  await wire.call('plugins.setEnabled', { id, enabled: true })
  const binding = (await wire.call('daemon.info', {})).pluginBindings['header.ctx_stat']
  assert.equal(binding.command, id + '.inspect')
  const requests = []
  let published = binding
  const gate = Promise.withResolvers()
  let held = false
  const { context, page, errors } = await site.open({ width: 390, height: 844 }, {
    routeRPC: () => ({
      request({ method, params }) {
        if (method === 'plugins.run') requests.push([params.name, params.binding, 'blocks' in params])
        if (method === 'session.new' || method === 'session.submit') requests.push(method)
      },
      response(frame) {
        if (frame.event === 'plugins.commandsChanged') published = frame.data.bindings?.['header.ctx_stat']
        if (!held && frame.result?.open?.title === 'Usage probe') {
          held = true
          return gate.promise
        }
      },
    }),
  })
  t.after(() => context.close())
  page.setDefaultTimeout(10000)
  await send(page, prompt)
  await page.getByText('Fixture prompt completed').first().waitFor()
  await page.getByTestId('stop').waitFor({ state: 'hidden' })
  assert.ok(requests.includes('session.submit'))
  requests.length = 0
  const draft = page.getByTestId('composer-input')
  await draft.fill('Unsent draft')
  const header = page.getByTestId('header-ctx')
  const probe = page.getByRole('dialog', { name: 'Usage probe' })
  const usage = page.getByTestId('header-ctx-detail')
  const unavailable = usage.getByText('Detailed context is unavailable.')
  async function closeUsage() {
    assert.match(await usage.innerText(), /43,520 \/ 128,000 tokens/)
    await page.keyboard.press('Escape')
    await usage.waitFor({ state: 'detached' })
    assert.ok(await header.evaluate(el => el === document.activeElement), 'close returns focus to the usage button')
    assert.equal(await draft.inputValue(), 'Unsent draft')
  }

  // Revoke while the real modal reply is in transit. Fallback must not wait for it.
  const firstRun = [binding.command, binding.id, false]
  try {
    await header.click()
    await waitBeforeDeadline(() => held, 5000, 'usage probe reply')
    assert.equal(await unavailable.count(), 0)
    await wire.call('plugins.setEnabled', { id, enabled: false })
    await unavailable.waitFor()
    assert.equal(published, undefined)
  } finally {
    gate.resolve()
  }
  await wire.call('plugins.setEnabled', { id, enabled: true })
  await waitBeforeDeadline(() => published?.command === binding.command, 5000, 'replacement binding')
  assert.equal(await probe.count(), 0, 'late reply cannot replace native usage')
  assert.ok(await unavailable.isVisible())
  assert.deepEqual(requests, [firstRun])
  await closeUsage()

  // Deliver both activations before Vue paints the blocking overlay.
  await header.evaluate(el => { el.click(); el.click() })
  const cell = probe.getByRole('cell', { name: long, exact: true })
  await cell.waitFor()
  assert.ok(await cell.evaluate(el => el.scrollWidth <= el.clientWidth && el.getBoundingClientRect().right <= innerWidth))
  assert.ok(await probe.evaluate(el => el.scrollWidth <= el.clientWidth))
  const run = [published.command, published.id, false]
  assert.deepEqual(requests, [firstRun, run])
  await page.keyboard.press('Escape')
  await probe.waitFor({ state: 'detached' })
  await header.click()
  await unavailable.waitFor()
  assert.match(await usage.innerText(), /43,520 \/ 128,000 tokens/)
  await wire.call('plugins.setEnabled', { id, enabled: false })
  await waitBeforeDeadline(() => !published, 5000, 'header binding removal')
  assert.ok(await unavailable.isVisible(), 'removing a failed plugin leaves native usage readable')
  assert.deepEqual(requests, [firstRun, run, run])
  await closeUsage()
  await header.click()
  await usage.waitFor()
  assert.equal(await unavailable.count(), 0)
  await closeUsage()
  assert.deepEqual(requests, [firstRun, run, run])
  assert.deepEqual(errors, [])
})
