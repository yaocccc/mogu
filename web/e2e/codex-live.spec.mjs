import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { browserFixture, poll, send } from './helpers.mjs'
import { configure, home, journal } from './codex-fixture.mjs'

const site = browserFixture()

// Keep counting subscriptions per real socket across reloads and reconnects.
// Do not serialize thousands of unrelated events or MiB of tool output to Node.
function monitorLive() {
  window.__observeRPC = (id, event, data) => {
    const frame = JSON.parse(data)
    if (event === 'framesent' && frame.method === 'session.subscribe') window.__recordRPC(id, 'subscribe')
    if (event === 'framereceived' && frame.data?.windowReset) window.__recordRPC(id, 'reset')
  }
}

async function watchHeader(page) {
  await page.getByTestId('main-header').evaluate(header => {
    window.flashes = 0
    new MutationObserver(() => {
      if (/Syncing|正在同步|Retry sync|重新同步/.test(header.innerText)) window.flashes++
    }).observe(header, { childList: true, subtree: true, characterData: true })
  })
}

// Playwright visibility alone would also accept rows far below the scrollport.
async function inView(row) {
  await row.waitFor()
  await poll(() => row.evaluate(el => {
    const box = el.getBoundingClientRect()
    const port = el.closest('[data-testid="transcript"]').getBoundingClientRect()
    return box.top >= port.top && box.bottom <= port.bottom
  }), 3000, `transcript did not follow ${row}`)
}

async function checkHistory(transcript, items) {
  await poll(async () => {
    if (!await transcript.getByTestId('history-top').count()) return true
    await transcript.press('Home')
    return false
  }, 15000, 'did not load the beginning of the interrupted turn')
  // Exclude the action buttons on user rows and the separate interruption notice.
  const rows = transcript.locator('[data-role="user"] > div:first-child, [data-role="reply"], [data-role="error"]')
  const texts = (await rows.allTextContents()).map(s => s.trim())
  assert.equal(texts.length, items.length)
  items.forEach((item, i) => assert.equal(texts[i], item.text ?? item.content[0].text, `native item ${i}`))
}

// Cross the 256-row preview and 512-row live tail, not just a short turn.
// The Go wire tests verify every row at full volume on every run. Stress
// also renders all 1100 paced and 2200 unpaced items through Chromium.
const stress = process.env.MOGU_STRESS === '1'
const pastTail = 512 + 32
for (const [name, config] of [
  ['long output', { liveProgress: stress ? 1100 : pastTail }],
  ['large tools', { liveTools: 5, liveProgress: 2 }],
  ['event burst', { liveProgress: stress ? 2200 : pastTail, liveBurst: true }],
]) {
  test(`Codex stays live after ${name}`, async t => {
    const reload = name === 'long output'
    const before = journal().length
    configure({ holdTurn: true, ...config })
    const sockets = new Set()
    let subscribes = 0, resets = 0, flashes = 0
    const touch = name === 'large tools'
    const { page, context, errors } = await site.open(undefined, { hasTouch: touch, initRPC: monitorLive, onSocket(ws) {
      ws.on('subscribe', () => {
        sockets.add(ws)
        subscribes++
      })
      ws.on('reset', () => { resets++ })
    } })
    // All three pages share a daemon. Closing a page leaves its held turn
    // running, so the next page would also subscribe to that session.
    let cleanupTurn
    t.after(async () => {
      try { await cleanupTurn?.() } finally { await context.close() }
    })
    page.setDefaultTimeout(10000)
    await watchHeader(page)
    await page.getByTestId('model-button').click()
    await page.locator('[data-filter="cx"]').click()
    await page.locator('[data-backend="cx"][data-model="codex-fixture"]').click()
    await send(page, `begin ${name}`)
    const transcript = page.getByTestId('transcript')
    const stop = page.getByTestId('stop')
    const interrupt = async () => {
      cleanupTurn = undefined // never retry a Stop whose outcome is unknown
      await stop.click()
      await stop.waitFor({ state: 'hidden' })
      await transcript.getByText('interrupted', { exact: true }).waitFor()
    }
    cleanupTurn = interrupt
    const latest = transcript.getByText(`progress ${config.liveProgress - 1}`, { exact: true })
    const checkSteer = async (text, index) => {
      await inView(transcript.locator('[data-role="user"]').getByText(text, { exact: true }))
      await inView(transcript.getByText('steer received', { exact: true }).nth(index))
      await stop.waitFor()
      assert.doesNotMatch(await transcript.textContent(), /Conversation Handoff|## Current Request/)
    }
    await inView(latest)
    if (config.liveTools) await transcript.getByTestId('tool-group').first().waitFor()
    await stop.waitFor()
    const sendDuringTurn = async text => {
      const input = page.getByTestId('composer-input')
      await input.fill(text)
      assert.equal(await page.getByTestId('steer').count(), 0)
      const button = page.getByTestId('send')
      if (touch) await button.tap()
      else if (reload) await input.press('Enter')
      else await button.click()
    }
    await sendDuringTurn('keep going')
    await checkSteer('keep going', 0)
    if (reload) {
      flashes += await page.evaluate(() => window.flashes)
      await page.reload()
      await watchHeader(page)
      await inView(latest)
      await checkSteer('keep going', 0)
      await sendDuringTurn('after refresh')
      await checkSteer('after refresh', 1)
    }

    // Never re-subscribe on a live socket. A burst can fill the peer's
    // outbound queue; allow one reconnect, not a retry loop.
    assert.equal(resets, 0)
    assert.equal(subscribes, sockets.size)
    if (config.liveBurst) assert.ok(sockets.size === 1 || sockets.size === 2)
    else assert.equal(sockets.size, reload ? 2 : 1)
    const live = subscribes
    await interrupt()
    const actions = journal().slice(before).filter(x => x.action.startsWith('turn/'))
    assert.deepEqual(actions.map(x => x.action), ['turn/start', 'turn/steer', ...(reload ? ['turn/steer'] : []), 'turn/interrupt'])
    assert.equal(new Set(actions.map(x => x.turn)).size, 1)
    const { turns: [turn] } = JSON.parse(readFileSync(join(home, 'fixture-threads', actions[0].thread + '.json'), 'utf8'))
    assert.equal(turn.status, 'interrupted')
    assert.equal(turn.items.length, config.liveProgress + (config.liveTools ?? 0) + (reload ? 5 : 3))
    if (config.liveTools) {
      const outputs = turn.items.filter(item => item.type === 'commandExecution')
      assert.equal(outputs.length, 5)
      for (const item of outputs) assert.equal(item.aggregatedOutput.length, 1 << 20)
    }
    if (!config.liveTools) await checkHistory(transcript, turn.items)
    assert.doesNotMatch(await transcript.textContent(), /Conversation Handoff|## Current Request/)
    flashes += await page.evaluate(() => window.flashes)
    t.diagnostic(`subscriptions live/total=${live}/${subscribes}, resets=${resets}, sync flashes=${flashes}, native items=${turn.items.length}`)
    assert.equal(flashes, 0)
    // The two long native histories exceed the window and replace it once.
    assert.equal(resets, config.liveTools ? 0 : 1)
    assert.equal(subscribes, live + resets)
    assert.deepEqual(errors, [])
  })
}
