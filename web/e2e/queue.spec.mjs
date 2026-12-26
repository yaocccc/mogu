import { test } from 'node:test'
import assert from 'node:assert/strict'
import { afterLayout, browserFixture, poll, send, sendSettled, shot, waitForPalette } from './helpers.mjs'
import { snapshotOrPatchMeta } from './rpc.mjs'
import { configure, journal } from './codex-fixture.mjs'

const site = browserFixture()

test('queued next retains its submitted route, can be cancelled, and never reaches native', async t => {
  const before = journal().length
  try {
    configure({ holdTurn: true })
    const queued = new Map()
    const { context, page, errors } = await site.open(undefined,{
      onSocket: ws => ws.on('framereceived', f => {
        const {result,data} = JSON.parse(f.payload)
        for (const op of (result?.meta ?? data?.meta)?.pendingOperations ?? []) {
          if (op.state === 'queued') queued.set(op.operationId,op.routeId)
        }
      })
    })
    t.after(() => context.close())
    await page.getByTestId('model-button').click()
    await page.locator('[data-filter="cx"]').click()
    await page.locator('[data-backend="cx"][data-model="codex-fixture"]').click()
    await send(page,'hold this turn')
    await page.getByTestId('stop').waitFor()
    // Stop can appear before the held turn is accepted by the backend.
    await page.locator('[data-role="user"]').filter({hasText:'hold this turn'}).waitFor({timeout:15000})
    await page.getByTestId('composer-input').fill('queue then cancel')
    await page.getByTestId('steer').waitFor({ timeout: 5000 })
    await page.getByTestId('send').click()
    await page.getByTestId('queued-message').filter({hasText:'queue then cancel'}).waitFor()
    await page.getByTestId('model-button').click()
    assert.equal(await page.locator('[data-backend="pi"]').count(), 0)
    await page.keyboard.press('Escape')
    await page.getByTestId('queued-message').filter({hasText:'queue then cancel'}).waitFor()
    assert.equal(queued.size,1)
    const original = [...queued.entries()][0]
    queued.clear()
    await page.reload() // operation ID and author's unsent text survive; no queue replay
    await page.getByTestId('queued-message').filter({hasText:'queue then cancel'}).waitFor()
    assert.deepEqual([...queued.entries()],[original])
    await page.getByRole('button',{name:'Cancel',exact:true}).click()
    await page.getByRole('button',{name:'Cancel',exact:true}).waitFor({state:'hidden'})
    assert.equal(await page.getByTestId('composer-input').inputValue(),'queue then cancel')
    await page.getByTestId('stop').click()
    await page.getByTestId('stop').waitFor({state:'hidden'})
    assert.equal(await page.locator('[data-role="user"]').filter({hasText:'queue then cancel'}).count(),0)
    assert.deepEqual(errors,[])
    const turns = journal().slice(before).filter(r => r.action.startsWith('turn/'))
    assert.deepEqual(turns.map(r => r.action), ['turn/start', 'turn/interrupt'])
    assert.equal(turns[0].turn, turns[1].turn)
  } finally { configure({}) }
})

const QUEUE = ['turn left at the next step', 'then summarise what changed']
async function queuePage() {
  const resumed = []
  const opened = await site.open(undefined, { routeRPC: () => ({
    request(f) {
      if (f.method === 'session.resumePending') {
        resumed.push(f.params)
        return { id: f.id, result: {} }
      }
    },
    response(f) {
      const meta = snapshotOrPatchMeta(f)
      if (!meta?.logicalId || meta.phase !== 'live' || meta.busy) return
      meta.queuePaused = true
      meta.pendingOperations = QUEUE.map((_, i) => ({ logicalId: meta.logicalId, operationId: 'q' + i, state: 'queued', intent: 'next' }))
      meta.queuedPreviews = Object.fromEntries(QUEUE.map((text, i) => ['q' + i, { text }]))
      return f
    },
  }) })
  const { page } = opened
  await page.getByTestId('model-button').click()
  await page.locator('[data-backend="pi"][data-model="fixture-model"]').click()
  await sendSettled(page, 'hi queue')
  await page.getByTestId('queued-message').first().waitFor({ timeout: 10000 })
  return { ...opened, resumed }
}

test('queued messages: visible in the conversation with cancel and resume', async () => {
  const { context, page, errors, resumed } = await queuePage()
  assert.equal(await page.getByTestId('queue-cancel').count(), 2)
  assert.deepEqual(await page.getByTestId('queued-message').allInnerTexts(), QUEUE)
  assert.equal(await page.getByTestId('queued-label').innerText(), 'Queued · 2')
  const dashed = await page.getByTestId('queued-message').first().evaluate((el) => getComputedStyle(el).borderStyle)
  assert.notEqual(dashed, 'dashed')
  // Aligned with your own bubbles on the right.
  const user = await page.locator('[data-role="user"] > div').last().boundingBox()
  const q = await page.getByTestId('queued-message').first().boundingBox()
  assert.ok(Math.abs(user.x + user.width - (q.x + q.width)) <= 1, 'queued bubbles keep the user side')
  const desktop = await shot(page, 'composer-queued-light')

  // Change theme and width on this real session rather than starting
  // three additional writers just to measure the same two bubbles.
  const shots = [desktop]
  for (const [name, viewport, scheme] of [
    ['composer-queued-dark', { width: 1440, height: 900 }, 'dark'],
    ['composer-queued-phone-light', { width: 390, height: 844 }, 'light'],
    ['composer-queued-phone-dark', { width: 390, height: 844 }, 'dark'],
  ]) {
    await page.setViewportSize(viewport)
    await page.emulateMedia({ colorScheme: scheme })
    await waitForPalette(page, scheme)
    await afterLayout(page)
    const bubble = await page.getByTestId('queued-message').last().boundingBox()
    assert.ok(bubble.x >= 0 && bubble.x + bubble.width <= viewport.width, name + ': bubble leaves the screen')
    await page.getByTestId('queue-resume').waitFor()
    shots.push(await shot(page, name))
  }
  assert.deepEqual(resumed, [])
  await page.getByTestId('queue-resume').click()
  await poll(() => resumed.length === 1, 5000, 'resume not requested')
  assert.ok(resumed[0].session)
  assert.deepEqual(errors, [])
  console.log('screenshots', ...shots)
  await context.close()
})
