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

test('PTY and browser select for each other, approve, queue and reopen one logical conversation', async () => {
  const server = await serve()
  let tui, browser
  const frames = []
  try {
    browser = await launch()
    const {
      page,
      errors
    } = await open(browser, server.base, undefined, {
      onSocket: ws => ws.on('framesent', f => {
        const q = JSON.parse(f.payload);
        if (q.method && ['session.open', 'session.submit', 'session.new', 'session.selectRoute', 'client.enableFeatures'].includes(q.method)) frames.push({
          method: q.method,
          params: q.params
        })
      })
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
    // TUI picks the target for the Web author; Web has not selected Codex.
    config({
      approvalBeforeAck: true,
      requests: ['command']
    })
    await tui.selectCodex()
    await until(() => page.getByTestId('model-name').innerText(), s => s.includes('codex-fixture'), 'browser saw PTY selection')
    assert.deepEqual(calls(), {
      cx: 0,
      pi: 1,
      approvals: 0
    })
    await send(page, forward)
    await page.getByTestId('extension-dialog').filter({
      hasText: 'fixture action'
    }).waitFor()
    await tui.wait(/fixture action/);
    await tui.save('02-approval');
    await shot(page, '02-approval');
    await tui.keys('y')
    await text(page, forward);
    await tui.wait(/fixture answer/)
    assert.deepEqual(calls(), {
      cx: 1,
      pi: 1,
      approvals: 1
    })
    // The reverse submit is typed in the terminal. A stale TUI selection
    // version cannot receive a dispatch permit for the newly selected route.
    await route(page, 'pi', 'fixture-model')
    await tui.wait(/next[^\n]*fixture-model/i, 'PTY saw Web selection')
    await tui.keys(reverse + '\r');
    await text(page, reverse);
    await tui.wait(/cross-terminal[\s\S]+Fixture prompt completed/)
    const screen = await tui.screen();
    assert.match(screen, /cross-seed[\s\S]+cross-browser[\s\S]+cross-terminal/)
    await tui.save('03-reverse');
    await shot(page, '03-reverse')
    assert.deepEqual(await page.locator('[data-role="user"]').allTextContents().then(v => v.map(s => [seed, forward, reverse].find(x => s.includes(x)))), [seed, forward, reverse])
    assert.deepEqual((await page.getByTestId('segment-source').allTextContents()).map(s => s.match(/\b(pi|cx)\b/i)?.[1].toLowerCase()), ['pi', 'cx', 'pi'])
    assert.match(screen, /Source · pi[\s\S]+Source · cx[\s\S]+Source · pi/)
    config({
      holdTurn: true
    });
    await route(page, 'cx', 'codex-fixture');
    await send(page, 'cross-hold');
    await page.getByTestId('stop').waitFor()
    await page.getByTestId('composer-input').fill('cross-never-sent');
    await page.getByRole('button', {
      name: 'Next',
      exact: true
    }).click()
    await page.getByText(/Queued · cx · codex-fixture/).first().waitFor();
    await tui.wait(/Queued · cx · codex-fixture/)
    await route(page, 'pi', 'fixture-model');
    await tui.wait(/next[^\n]*fixture-model/i, 'new selection while queue is frozen')
    await page.getByText(/Queued · cx · codex-fixture/).first().waitFor();
    await tui.wait(/Queued · cx · codex-fixture/)
    await tui.save('04-queue');
    await shot(page, '04-queue');
    await page.getByRole('button', {
      name: 'Cancel',
      exact: true
    }).click();
    await page.getByTestId('stop').click()
    await page.getByTestId('stop').waitFor({
      state: 'hidden'
    });
    await until(() => tui.screen(), s => !s.includes('Queued ·'), 'PTY saw cancellation')
    const before = calls();
    assert.deepEqual(before, {
      cx: 2,
      pi: 2,
      approvals: 1
    })
    const boundary = frames.length;
    await page.reload();
    await text(page, reverse);
    await tui.close();
    tui = terminal();
    await tui.wait(/cross-terminal/)
    await tui.save('05-reopen');
    await shot(page, '05-reopen')
    assert.ok(frames.slice(boundary).some(q => q.method === 'session.open' && q.params.logicalId));
    assert.ok(!frames.slice(boundary).some(q => q.method === 'session.submit'))
    assert.deepEqual(calls(), before);
    assert.deepEqual(errors, [])
    const op = frames.find(q => q.method === 'session.submit' && q.params.text === forward).params
    const change = frames.find(q => q.method === 'session.selectRoute' && q.params.expectedSelectionVersion === op.expectedSelectionVersion).params
    // Read-only inspection of sandbox evidence. No test-side WS writes.
    const id = frames.slice(boundary).find(q => q.method === 'session.open').params.logicalId
    const ledger = JSON.parse(execFileSync('python3', ['-c', `import sys, json, sqlite3\ndb=sqlite3.connect('file:'+sys.argv[1]+'?mode=ro',uri=True)\nprint(json.dumps(db.execute("select route,expected_version,stage from operations where kind like 'submit:%' and logical_id=? order by rowid", (sys.argv[2],)).fetchall()))`, join(root, 'state/sessions/index.sqlite'), id], {
      encoding: 'utf8'
    }))
    assert.equal(ledger.length, 5);
    assert.deepEqual(ledger[1], [op.routeId, op.expectedSelectionVersion, 'completed']);
    assert.deepEqual(ledger[2], [change.routeId, change.expectedSelectionVersion + 1, 'completed']);
    assert.deepEqual(ledger[4], [op.routeId, change.expectedSelectionVersion + 2, 'cancelled'])
    writeFileSync(join(root, 'evidence.json'), JSON.stringify({
      logicalId: id,
      ledger,
      calls: before
    }, null, 2))
  } finally {
    if (tui) await tui.close();
    if (browser) await browser.close()
    await server.close()
  }
})
