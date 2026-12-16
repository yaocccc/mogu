import { test } from 'node:test'
import assert from 'node:assert/strict'
import { mkdir, readFile, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { browserFixture, pairPage, send, shot, Wire } from './helpers.mjs'

const snapshot = JSON.parse(await readFile(new URL('../../tests/fixtures/context.json', import.meta.url), 'utf8'))
const site = browserFixture(async () => {
  const root = process.env.MOGU_E2E
  assert.match(root, /^\/tmp\/mogu-e2e\.\w+$/)
  assert.equal(process.env.HOME, join(root, 'home'))
  assert.equal(process.env.MOGU_STATE_DIR, join(root, 'state'))
  const dir = join(root, 'state', 'plugins')
  await mkdir(dir, { mode: 0o700 })
  const code = await readFile(new URL('../../examples/plugins/context.lua', import.meta.url))
  await writeFile(join(dir, 'context.lua'), code, { flag: 'wx', mode: 0o600 })
  const wire = new Wire()
  await wire.connect()
  try {
    await wire.call('plugins.setEnabled', { id: 'context', enabled: true })
  } finally {
    wire.close()
  }
})

for (const mobile of [false, true]) {
  const device = mobile ? 'mobile' : 'desktop'
  test(`/context shows session usage, tools and injected skills on ${device}`, async t => {
    const context = await site.browser.newContext({
      viewport: mobile ? { width: 390, height: 844 } : { width: 1440, height: 900 },
      isMobile: mobile, hasTouch: mobile, locale: 'en-US',
    })
    t.after(() => context.close())
    const page = await context.newPage()
    const errors = []
    page.on('pageerror', e => errors.push(String(e)))
    page.setDefaultTimeout(10000)
    await pairPage(page, site.base)
    const activate = locator => mobile ? locator.tap() : locator.click()
    async function submit(text) {
      if (!mobile) return send(page, text)
      await page.getByTestId('composer-input').fill(text)
      await page.getByTestId('send').tap()
    }

    await page.getByTestId('home').waitFor()
    await submit('Review the current project')
    await page.getByText('Fixture prompt completed').first().waitFor()
    await page.getByTestId('stop').waitFor({ state: 'hidden' })
    const panel = page.getByTestId('plugin-panel')
    const header = page.getByTestId('header-ctx')
    await header.waitFor()
    assert.equal(await header.evaluate(el => getComputedStyle(el).cursor), 'pointer')
    const draft = page.getByTestId('composer-input')
    await draft.fill('Unsent draft')
    await activate(header)
    await panel.getByRole('tab', { name: 'Overview', selected: true }).waitFor()
    await panel.getByText('43,520 / 128,000 tokens').waitFor()
    await activate(panel.locator('[data-close]'))
    await panel.waitFor({ state: 'detached' })
    assert.equal(await draft.inputValue(), 'Unsent draft')
    await submit('/context')

    const list = panel.getByRole('tabpanel')
    const search = list.getByRole('searchbox', { name: 'Search items' })
    const clear = list.getByRole('button', { name: 'Clear search' })
    const detail = panel.getByTestId('plugin-panel-detail')
    const items = panel.getByTestId('plugin-panel-item')
    const focused = locator => locator.evaluate(el => el === document.activeElement)
    const prefix = mobile ? 'context-mobile' : 'context'
    const unavailable = page.getByText(/Select a (live )?Pi session|This session is not live|No snapshot\. Load context\.ts/)
    await panel.or(unavailable).first().waitFor()
    if (await unavailable.isVisible()) assert.fail(await unavailable.innerText())
    await panel.getByRole('tab', { name: 'Overview', selected: true }).waitFor()
    await list.getByText('43,520 / 128,000 tokens').waitFor()
    assert.equal(await list.getByRole('meter', { name: '43,520 / 128,000 tokens' }).getAttribute('aria-valuenow'), '0.34')
    assert.equal(await search.count(), 0)
    for (const tokens of [snapshot.promptTokens, snapshot.toolTokens, snapshot.skillTokens]) {
      await list.getByText('≈' + tokens.toLocaleString('en-US'), { exact: true }).waitFor()
    }
    assert.equal(await detail.count(), 0)
    const overview = await list.boundingBox()
    await shot(page, prefix + '-overview')

    if (snapshot.messages) {
      await activate(panel.getByRole('tab', { name: 'Messages', exact: true }))
      assert.equal(await list.getByRole('heading').first().innerText(), 'Active messages')
      await list.getByText(/Cache read: 21,504\s+·\s+Cache write: 1,024/).waitFor()
      assert.equal(await search.count(), 0)
      await shot(page, prefix + '-messages')
    }

    await activate(panel.getByRole('tab', { name: `Tools (${snapshot.toolCount})` }))
    assert.equal(await items.count(), snapshot.toolCount)
    const tool = snapshot.tools[0]
    if (mobile) {
      assert.equal(await detail.count(), 0)
      assert.ok((await items.first().boundingBox()).height >= 44)
    } else {
      await detail.getByText(tool.description, { exact: true }).waitFor()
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
      await panel.getByText(`1 / ${snapshot.toolCount}`, { exact: true }).waitFor()
    } else {
      await page.keyboard.press('ArrowDown')
      assert.ok(await focused(items.first()))
      await page.keyboard.press('ArrowDown')
      await detail.getByText(snapshot.tools[1].description, { exact: true }).waitFor()
      assert.ok(await focused(items.nth(1)))
      await activate(items.first())
      assert.ok(await focused(items.first()))
      await page.keyboard.press('ArrowRight')
      assert.ok(await focused(detail))
      assert.ok(await list.isVisible())
    }
    await detail.getByText(tool.description, { exact: true }).waitFor()
    assert.ok(await detail.evaluate(el => el.scrollWidth <= el.clientWidth))
    const rows = await detail.locator('tbody tr').evaluateAll(rows => rows.map(row => Array.from(row.cells, cell => cell.innerText)))
    assert.deepEqual(rows, tool.params.map(p => [p.name, p.type, p.required ? 'Yes' : 'No']))
    await shot(page, prefix + '-tool-detail')

    if (mobile) await activate(panel.getByTestId('plugin-panel-back'))
    else await page.keyboard.press('Escape')
    await list.waitFor()
    assert.ok(await focused(items.first()))
    assert.equal(await items.first().getAttribute('aria-current'), 'true')
    const composer = page.getByTestId('composer-input')
    const before = await composer.inputValue()
    if (mobile) {
      assert.ok((await search.boundingBox()).height >= 44)
      await search.tap()
      await search.fill('ignoreCase')
      assert.ok((await clear.boundingBox()).height >= 44)
    } else {
      await page.keyboard.press('/')
      assert.ok(await focused(search))
      await page.keyboard.type('ignoreCase')
    }
    assert.equal(await items.count(), 1)
    await items.getByText(tool.name, { exact: true }).waitFor()
    assert.equal(await list.getByRole('status').innerText(), `1 / ${snapshot.toolCount}`)
    if (mobile) assert.equal(await detail.count(), 0)
    else await detail.getByRole('cell', { name: 'ignoreCase' }).waitFor()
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
    await detail.getByRole('cell', { name: 'ignoreCase' }).waitFor()
    if (mobile) await panel.getByTestId('plugin-panel-back').tap()
    else await page.keyboard.press('Escape')
    assert.ok(await focused(items.first()))
    assert.equal(await search.inputValue(), 'ignoreCase')
    if (mobile) await clear.tap()
    else await page.keyboard.press('Escape')
    assert.ok(await focused(search))
    assert.equal(await search.inputValue(), '')
    assert.equal(await items.count(), snapshot.toolCount)
    if (mobile) await search.fill('[no such tool]')
    else await page.keyboard.type('[no such tool]')
    await list.getByText('No matches', { exact: true }).waitFor()
    assert.equal(await items.count(), 0)
    assert.equal(await detail.count(), 0)
    assert.equal(await composer.inputValue(), before)

    await activate(panel.getByRole('tab', { name: `Skills (${snapshot.skillCount})` }))
    assert.equal(await search.inputValue(), '')
    assert.equal(await items.count(), snapshot.skillCount)
    const skill = snapshot.skills[0]
    if (mobile) await activate(items.filter({ hasText: skill.name }))
    else {
      await page.keyboard.press('ArrowDown')
      await page.keyboard.press('Enter')
      assert.ok(await focused(detail))
    }
    await detail.getByText(skill.description, { exact: true }).waitFor()
    assert.equal(await detail.getByRole('table').count(), 0)
    await shot(page, prefix + '-skill-detail')
    assert.deepEqual(errors, [])
  })
}
