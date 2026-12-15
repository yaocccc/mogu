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
    await submit('/context')

    const panel = page.getByTestId('plugin-panel')
    const list = panel.getByRole('tabpanel')
    const detail = panel.getByTestId('plugin-panel-detail')
    const items = panel.getByTestId('plugin-panel-item')
    const prefix = mobile ? 'context-mobile' : 'context'
    const unavailable = page.getByText(/Select a (live )?Pi session|This session is not live|No snapshot\. Load context\.ts/)
    await panel.or(unavailable).first().waitFor()
    if (await unavailable.isVisible()) assert.fail(await unavailable.innerText())
    await panel.getByRole('tab', { name: 'Overview', selected: true }).waitFor()
    await list.getByText('43,520 / 128,000 tokens').waitFor()
    assert.equal(await list.getByRole('meter').getAttribute('aria-valuenow'), '0.34')
    for (const tokens of [snapshot.promptTokens, snapshot.toolTokens, snapshot.skillTokens]) {
      await list.getByText('≈' + tokens.toLocaleString('en-US'), { exact: true }).waitFor()
    }
    await shot(page, prefix + '-overview')

    await activate(panel.getByRole('tab', { name: `Tools (${snapshot.toolCount})` }))
    assert.equal(await items.count(), snapshot.toolCount)
    await shot(page, prefix + '-tools')
    const tool = snapshot.tools[0]
    await activate(items.filter({ hasText: tool.name }))
    await detail.getByText(tool.description, { exact: true }).waitFor()
    const rows = await detail.locator('tbody tr').evaluateAll(rows => rows.map(row => Array.from(row.cells, cell => cell.innerText)))
    assert.deepEqual(rows, tool.params.map(p => [p.name, p.type, p.required ? 'Yes' : 'No']))
    await shot(page, prefix + '-tool-detail')

    await activate(panel.getByTestId('plugin-panel-back'))
    await activate(panel.getByRole('tab', { name: `Skills (${snapshot.skillCount})` }))
    assert.equal(await items.count(), snapshot.skillCount)
    const skill = snapshot.skills[0]
    await activate(items.filter({ hasText: skill.name }))
    await detail.getByText(skill.description, { exact: true }).waitFor()
    assert.equal(await detail.getByRole('table').count(), 0)
    assert.deepEqual(errors, [])
  })
}
