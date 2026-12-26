import { test } from 'node:test'
import assert from 'node:assert/strict'
import { browserFixture, observeSubmissions, poll, send, shot, waitForPalette } from './helpers.mjs'
import { configure, journal } from './codex-fixture.mjs'

const site = browserFixture()

test('busy Send uses the current Codex turn once, including across reload', async t => {
  try {
    configure({ holdTurn: true })
    const actions = () => journal().filter(x => x.action.startsWith('turn/'))
    const { calls, onSocket } = observeSubmissions()
    const { context, page, errors } = await site.open(undefined, { onSocket })
    t.after(() => context.close())
    await page.getByTestId('model-button').click()
    await page.locator('[data-filter="cx"]').click()
    await page.locator('[data-backend="cx"][data-model="codex-fixture"]').click()
    await send(page,'hold this turn')
    await page.getByTestId('stop').waitFor()
    // Stop can appear before the held turn is accepted by the backend.
    await page.locator('[data-role="user"]').filter({hasText:'hold this turn'}).waitFor({timeout:15000})
    const start = actions().at(-1)
    assert.equal(start.action, 'turn/start')
    const input = page.getByTestId('composer-input')
    await input.fill('continue this turn')
    assert.equal(await page.getByTestId('steer').count(), 0)
    await page.getByTestId('send').click()
    const injected = page.locator('[data-role="user"]').filter({ hasText: 'continue this turn' })
    await injected.waitFor()
    assert.equal(await input.inputValue(), '')
    await page.getByTestId('model-button').click()
    assert.equal(await page.locator('[data-backend="pi"]').count(), 0)
    await page.keyboard.press('Escape')
    await page.reload()
    await injected.waitFor()
    await page.getByTestId('stop').click()
    await page.getByTestId('stop').waitFor({ state: 'hidden' })
    assert.equal(await injected.count(), 1)
    assert.equal(await input.inputValue(), '')
    assert.deepEqual(calls.map(p => p.text), ['hold this turn', 'continue this turn'])
    assert.ok(calls.every(p => !('intent' in p)))
    assert.equal(calls[1].session, calls[0].session)
    const native = actions().filter(x => x.thread === start.thread)
    assert.deepEqual(native.map(x => x.action), ['turn/start', 'turn/steer', 'turn/interrupt'])
    assert.ok(native.every(x => x.turn === start.turn))
    assert.deepEqual(errors,[])
  } finally { configure({}) }
})

test('busy Send stays visible after the Pi receipt while the held turn has no native item yet', async () => {
  const shots = []
  for (const [width, height] of [[1440, 900], [390, 844]]) {
    const { calls, completed, onSocket } = observeSubmissions()
    const { page, context, errors } = await site.open({ width, height }, { onSocket })
    try {
      await page.getByTestId('model-button').click()
      await page.locator('[data-backend="pi"][data-model="fixture-model"]').click()
      await send(page, '/controller-hold')
      const users = page.locator('[data-role="user"]')
      await users.filter({ hasText: '/controller-hold' }).waitFor()
      const before = await users.allTextContents()
      await page.getByTestId('stop').waitFor()
      const input = page.getByTestId('composer-input')
      await input.fill('check this during the run')
      await page.getByTestId('send').click()
      await poll(() => calls[1] && completed.has(calls[1].operationId), 10000, 'busy input not handled')
      assert.deepEqual(calls.map(p => p.text), ['/controller-hold', 'check this during the run'])
      assert.equal(calls[1].session, calls[0].session)
      assert.ok(calls.every(p => !('intent' in p)))
      assert.equal(await input.inputValue(), '')
      assert.ok(await page.getByTestId('stop').isVisible())
      assert.equal(await page.getByTestId('queued-message').count(), 0)
      assert.deepEqual(await users.allTextContents(), before)
      const echo = page.getByText('check this during the run', { exact: true })
      assert.equal(await echo.count(), 1, 'the accepted injection disappeared before native history arrived')
      assert.ok(await echo.isVisible())
      assert.equal(await page.getByTestId('pending').getByRole('status').count(), 0)
      for (const colorScheme of ['light', 'dark']) {
        await page.emulateMedia({ colorScheme })
        await waitForPalette(page, colorScheme)
        const button = await page.getByTestId('send').boundingBox()
        assert.ok(button.x >= 0 && button.x + button.width <= width)
        shots.push(await shot(page, 'composer-direct-' + width + '-' + colorScheme))
      }
      await send(page, 'second injection')
      await poll(() => calls[2] && completed.has(calls[2].operationId), 10000, 'second injection not handled')
      assert.deepEqual(await page.getByTestId('pending').allTextContents(), ['check this during the run', 'second injection'])
      await page.getByTestId('stop').click()
      await page.getByTestId('stop').waitFor({ state: 'hidden' })
      // The fixture never records injected prompts. Do not invent history after Stop.
      assert.equal(await page.getByTestId('pending').count(), 0)
      assert.equal(await echo.count(), 0)
      assert.equal(await input.inputValue(), '')
      assert.deepEqual(errors, [])
    } finally { await context.close() }
  }
  console.log('screenshots', ...shots)
})
