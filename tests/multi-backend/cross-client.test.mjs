import { test } from 'node:test'
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { terminal, until } from './cross-client-pty.mjs'
import { randomUUID } from 'node:crypto'
import { existsSync, openSync, closeSync, renameSync, rmSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { env, launch, open, send, serve, shot } from '../../web/e2e/helpers.mjs'

const root = process.env.MOGU_E2E
assert.match(root, /^\/tmp\/mogu-e2e\.[\w]+$/)
assert.equal(process.env.HOME, join(root, 'home'))
assert.equal(process.env.CODEX_HOME, join(root, 'codex'))
assert.equal(env.socket, join(root, 'state/daemon.sock'))
function publishConfig(path, json) {
  const tmp = path + '.' + randomUUID()
  const fd = openSync(tmp, 'wx', 0o600)
  try {
    try { writeFileSync(fd, json) } finally { closeSync(fd) }
    renameSync(tmp, path)
  } catch (err) {
    rmSync(tmp, { force: true })
    throw err
  }
}
const config = c => publishConfig(join(root, 'codex/fixture.json'), JSON.stringify(c))
const rows = p => existsSync(p) ? readFileSync(p, 'utf8').trim().split('\n').filter(Boolean).map(JSON.parse) : []
const calls = () => {
  const cx = rows(join(root, 'codex/fixture-counts.jsonl')),
    pi = rows(join(root, 'wire.jsonl'))
  return {
    cx: cx.filter(o => o.action === 'turn/start').length,
    pi: pi.filter(o => o.kind === 'settings_at_prompt').length,
    approvals: cx.filter(o => o.action === 'command-accepted').length
  }
}
const route = async (page, id, model) => {
  await page.getByTestId('model-button').click();
  await page.locator(`[data-filter="${id}"]`).click()
  await page.locator(`[data-backend="${id}"][data-model="${model}"]`).click()
}
const text = async (page, value) => page.locator('[data-role="user"]').filter({
  hasText: value
}).waitFor({
  timeout: 15000
})
const seed = 'cross-seed',
  forward = 'cross-browser',
  reverse = 'cross-terminal'

test('PTY and browser isolate inputs, approve, send mid-turn and reopen three native sessions', async () => {
  const server = await serve()
  let tui, browser
  const frames = [], creations = []
  try {
    browser = await launch()
    const {
      page,
      errors
    } = await open(browser, server.base, undefined, {
      onSocket: ws => {
        const pending = new Set()
        ws.on('framesent', f => {
          const q = JSON.parse(f.payload)
          if (q.method === 'session.new') pending.add(q.id)
          if (q.method === 'session.open' || q.method === 'session.submit') frames.push(q)
        })
        ws.on('framereceived', f => {
          const q = JSON.parse(f.payload)
          if (pending.delete(q.id)) creations.push(q.result.session.logicalId)
        })
      }
    })
    page.setDefaultTimeout(15000)
    await route(page, 'pi', 'fixture-model');
    await send(page, seed);
    await text(page, seed)
    await page.getByText(/Fixture prompt completed/).first().waitFor()
    tui = terminal();
    await tui.wait(/Create project/i);
    await tui.keys('\r');
    await until(tui.screen, s => !/Create project/i.test(s), 'project created');
    const shared = await tui.wait(/cross-seed/);
    const row = shared.split('\n').findIndex(r => r.indexOf(seed) >= 0 && r.indexOf(seed) < 28)
    assert.ok(row >= 0, 'seed in sidebar');
    await tui.keys(`\x1b[<0;9;${row+1}M\x1b[<0;9;${row+1}m`)
    await tui.wait(/Fixture prompt completed/);
    await tui.save('01-shared')
    // Existing sessions restrict /model to their owning backend; explicit
    // /handoff prepares an independent draft on the destination backend without
    // starting a writer or touching the other client's view.
    config({ approvalBeforeAck: true, requests: ['command'] })
    await page.getByTestId('model-button').click()
    assert.equal(await page.locator('[data-backend="cx"]').count(), 0)
    await page.keyboard.press('Escape')
    await send(page, '/handoff')
    await page.locator('[data-testid="handoff-choice"][data-backend="cx"]').click()
    await page.waitForFunction(() => document.querySelector('[data-testid="composer-input"]')?.value.startsWith('# Conversation Handoff'))
    assert.deepEqual(calls(), { cx: 0, pi: 1, approvals: 0 })
    assert.equal(frames.filter(q => q.method === 'session.submit').length, 1)
    const cxDraft = await page.getByTestId('composer-input').inputValue()
    await send(page, cxDraft + forward)
    await page.getByTestId('extension-dialog').filter({hasText:'fixture action'}).waitFor()
    assert.doesNotMatch(await tui.screen(), /fixture action|cross-browser/)
    assert.equal(creations.length, 2)
    const codex = creations[1]
    await tui.resume(codex)
    await tui.wait(/fixture action/)
    await tui.save('02-approval')
    await shot(page,'02-approval')
    await tui.keys('y')
    await text(page, forward)
    await tui.wait(/fixture answer/)
    assert.deepEqual(calls(), { cx: 1, pi: 1, approvals: 1 })
    // Explicit /handoff in TUI opens an independent Pi draft. The Web view on
    // Codex must see neither a change of model nor the new native stream.
    await tui.handoff('pi')
    assert.match(await page.getByTestId('model-name').innerText(), /codex-fixture/)
    await tui.keys(reverse+'\r')
    const screen = await tui.wait(/cross-terminal[\s\S]+Fixture prompt completed/)
    assert.match(screen,/cross-seed[\s\S]+cross-browser[\s\S]+cross-terminal/)
    assert.doesNotMatch(screen,/Source · (cx|pi)/)
    await tui.save('03-reverse')
    await shot(page,'03-reverse')
    const user = page.locator('[data-role="user"]')
    assert.equal(await user.count(),1)
    assert.match(await user.innerText(),/^# Conversation Handoff[\s\S]*cross-seed[\s\S]*## Current Request\s+cross-browser/)
    assert.doesNotMatch(await user.innerText(),/cross-terminal/)
    assert.equal(await page.getByTestId('segment-source').count(),0)
    assert.deepEqual(calls(), { cx: 1, pi: 2, approvals: 1 })
    const actions = () => rows(join(root, 'codex/fixture-counts.jsonl')).filter(o => o.action.startsWith('turn/'))
    const prior = actions().length
    config({ holdTurn:true })
    await send(page,'cross-hold')
    await page.getByTestId('stop').waitFor()
    await tui.resume(codex)
    await tui.wait(/cross-hold/)
    const input = page.getByTestId('composer-input')
    await input.fill('cross-followup')
    await input.press('Enter')
    await text(page,'cross-followup')
    const submitted = frames.filter(f => f.method === 'session.submit' && f.params.text === 'cross-followup')
    assert.equal(submitted.length, 1)
    assert.equal(Object.hasOwn(submitted[0].params, 'intent'), false)
    await tui.wait(/cross-hold[\s\S]+cross-followup/)
    await page.getByTestId('model-button').click()
    assert.equal(await page.locator('[data-backend="pi"]').count(), 0)
    await page.keyboard.press('Escape')
    await text(page,'cross-followup')
    await tui.wait(/cross-followup/)
    await tui.save('04-direct')
    await shot(page,'04-direct')
    await page.getByTestId('stop').click()
    await page.getByTestId('stop').waitFor({state:'hidden'})
    await tui.wait(/cross-followup[\s\S]+interrupted/)
    const native = actions().slice(prior)
    assert.deepEqual(native.map(o => o.action), ['turn/start','turn/steer','turn/interrupt'])
    const { thread, turn } = native[0]
    assert.ok(thread && turn && native.every(o => o.thread === thread && o.turn === turn))
    const before = calls()
    assert.deepEqual(before, { cx: 2, pi: 2, approvals: 1 })
    const boundary = frames.length
    await page.reload()
    await text(page,forward)
    await text(page,'cross-hold')
    await text(page,'cross-followup')
    assert.equal(await user.count(),3)
    assert.deepEqual((await user.locator(':scope > div:first-child').allTextContents()).slice(1),['cross-hold','cross-followup'])
    assert.doesNotMatch((await user.allTextContents()).join('\n'),/cross-terminal/)
    assert.ok(frames.slice(boundary).some(q => q.method === 'session.open' && q.params.logicalId === codex))
    assert.ok(!frames.slice(boundary).some(q => q.method === 'session.submit'))
    assert.deepEqual(calls(),before)
    assert.deepEqual(errors,[])
    const op = frames.find(q => q.method === 'session.submit' && q.params.text.endsWith(forward)).params
    // Read-only inspection of sandbox evidence. No test-side WS writes.
    const ledger = JSON.parse(execFileSync('python3', ['-c', `import sys, json, sqlite3
db=sqlite3.connect('file:'+sys.argv[1]+'?mode=ro',uri=True)
print(json.dumps(db.execute("select logical_id,route,thinking,stage,native_receipt from operations where kind like 'submit:%' order by rowid").fetchall()))`, join(root,'state/sessions/index.sqlite')], {encoding:'utf8'}))
    assert.equal(ledger.length,5)
    assert.equal(new Set(ledger.map(v=>v[0])).size,3)
    assert.deepEqual(ledger[1].slice(0,4),[codex,op.routeId,op.thinking ?? '','completed'])
    assert.equal(ledger[0][3],'completed')
    assert.equal(ledger[2][3],'completed')
    assert.equal(ledger[2][1],ledger[0][1])
    // Both accepted inputs share the receipt and the interrupted turn's outcome.
    for (const row of ledger.slice(3)) {
      assert.deepEqual(row.slice(0,2),[codex,op.routeId])
      assert.deepEqual(row.slice(3),['failed',turn])
    }
    await tui.close()
    tui = terminal()
    await tui.wait(/cross-seed|Conversation Handoff/)
    await tui.resume(ledger[2][0])
    await tui.wait(/cross-terminal/)
    await tui.save('05-reopen')
    await shot(page,'05-reopen')
    assert.deepEqual(actions().slice(prior),native)
    assert.deepEqual(calls(),before)
    writeFileSync(join(root,'evidence.json'),JSON.stringify({ledger,calls:before},null,2))
  } finally {
    if (tui) await tui.close();
    if (browser) await browser.close()
    await server.close()
  }
})
