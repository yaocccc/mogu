import { test } from 'node:test'
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { openSync, closeSync, renameSync, rmSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { launch, open, poll, send, serve, shot } from './helpers.mjs'
import { observeRPC, waitForReply } from './rpc.mjs'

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

test('backend tools keep instance exclusions separate and refresh across clients', async () => {
  const server = await serve()
  const browser = await launch()
  try {
    const desktop = await open(browser, server.base)
    const mobile = await open(browser, server.base, { width: 390, height: 844 }, { locale: 'zh-CN' })
    const panels = []
    for (const { page } of [desktop, mobile]) {
      await send(page, '/setting')
      await page.getByTestId('settings-tab-backend-tools').click()
      const panel = page.locator('[data-section="backend-tools"]')
      await panel.locator('select').selectOption('cx')
      assert.equal(await panel.locator('form').count(), 0)
      panels.push(panel)
    }
    const [left, right] = panels
    await left.locator('[data-tool="web_search"]').click()
    await right.locator('[data-tool="web_search"][aria-pressed="true"]').waitFor()
    await left.locator('select').selectOption('pi')
    await left.locator('form input').fill('web_search')
    await left.locator('form button').click()
    await left.locator('[data-tool="web_search"][aria-pressed="true"]').waitFor()
    await right.locator('[data-tool="web_search"]').click()
    await right.locator('[data-tool="web_search"][aria-pressed="false"]').waitFor()
    await right.locator('select').selectOption('pi')
    await right.locator('[data-tool="web_search"][aria-pressed="true"]').waitFor()
    assert.ok(await right.evaluate(el => el.scrollWidth <= el.clientWidth))
    await shot(mobile.page, 'backend-tools-mobile')
    await right.locator('[data-tool="web_search"]').click()
    await left.locator('[data-tool="web_search"]').waitFor({ state: 'detached' })
    assert.deepEqual([...desktop.errors, ...mobile.errors], [])
  } finally { await browser.close(); await server.close() }
})

test('mobile browser creates directly on Codex, reopens by ID and switches to Pi', async () => {
  const server = await serve()
  const browser = await launch()
  try {
    const { page, errors } = await open(browser, server.base, {width:390,height:844})
    const frames = []
    await observeRPC(page, server.base, ws => ws.on('framesent', f => { const q = JSON.parse(f.payload); frames.push({method:q.method, params:q.params}) }))
    const input = page.getByTestId('composer-input')
    await input.click()
    await page.getByTestId('model-button').click()
    await page.locator('[data-filter=""]').click()
    assert.ok(await page.locator('[data-backend="pi"]').count())
    assert.ok(await page.locator('[data-backend="cx"]').count())
    await shot(page, 'route-filter-all')
    await page.locator('[data-filter="cx"]').click()
    assert.equal(await page.locator('[data-backend="pi"]').count(), 0)
    await page.emulateMedia({ colorScheme: 'dark' })
    await page.getByTestId('model-panel').getByRole('slider').press('End')
    await page.getByTestId('thinking-levels').locator('input[aria-valuetext="high"]').waitFor()
    await page.waitForTimeout(250) // settle theme transitions before the shot
    await shot(page, 'route-filter-codex-dark')
    await page.locator('[data-backend="cx"][data-model="codex-fixture"]').click()
    await send(page, 'browser codex first')
    await page.locator('[data-role="user"]').filter({hasText:'browser codex first'}).waitFor({timeout:15000})
    const counts = () => readFileSync(join(process.env.CODEX_HOME,'fixture-counts.jsonl'),'utf8').trim().split('\n').map(JSON.parse)
    assert.equal(counts().filter(x => x.action === 'turn/start').length,1)
    await page.getByTestId('file-input').setInputFiles({name:'draft.png',mimeType:'image/png',buffer:Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==','base64')})
    await page.getByTestId('remove-image').waitFor()
    await input.fill('draft survives reload')
    await page.reload()
    await page.waitForFunction(() => document.querySelector('[data-testid="composer-input"]')?.value === 'draft survives reload')
    await page.locator('[data-role="user"]').filter({hasText:'browser codex first'}).waitFor()
    assert.equal(await page.getByTestId('remove-image').count(),0) // only draft text is persisted
    assert.ok(!frames.some(q=>q.method==='client.enableFeatures'))
    assert.ok(frames.some(q=>q.method==='session.open' && q.params.logicalId && !q.params.file))
    assert.ok(!frames.some(q=>q.method==='session.submit'))
    const restored = frames.find(q => q.method === 'session.open').params.logicalId
    await page.context().grantPermissions(['clipboard-read', 'clipboard-write'], { origin: server.base })
    await page.getByTestId('header-menu').click()
    await page.getByTestId('header-menu-copy-cwd').waitFor()
    assert.equal(await page.getByTestId('header-menu-copy-file').count(), 0)
    const copyID = page.getByTestId('header-menu-copy-id')
    assert.equal(await copyID.count(), 1)
    await copyID.click()
    await poll(async () => await page.evaluate(() => navigator.clipboard.readText()) === restored, 3000, 'expected the logical session ID')
    await input.click()
    await page.getByTestId('model-button').click()
    assert.equal(await page.locator('[data-testid="backend-filters"]').count(), 0)
    assert.equal(await page.locator('[data-backend="pi"]').count(), 0)
    await page.keyboard.press('Escape')
    await page.getByTestId('header-menu').click()
    await page.getByTestId('header-menu-handoff').click()
    await page.locator('[data-testid="handoff-choice"][data-backend="pi"]').click()
    await page.waitForFunction(() => document.querySelector('[data-testid="composer-input"]')?.value.startsWith('# Conversation Handoff'))
    assert.equal(await page.getByText(/Start a separate blank session|另建空白会话/).count(), 0)
    assert.equal(await page.getByTestId('open-handoff-draft').count(), 0)
    assert.equal(frames.filter(q => q.method === 'session.handoff').length, 1)
    assert.equal(frames.filter(q => q.method === 'session.new').length, 0)
    assert.equal(frames.filter(q => q.method === 'session.submit').length, 0)
    assert.equal(counts().filter(x => x.action === 'turn/start').length, 1)
    const prepared = await input.inputValue()
    assert.match(prepared, /^# Conversation Handoff[\s\S]*browser codex first[\s\S]*fixture answer[\s\S]*## Current Request\s*$/)
    await send(page, prepared + 'browser pi second')
    await page.locator('[data-role="user"]').filter({hasText:'browser pi second'}).waitFor({timeout:15000})
    const creations = frames.filter(q => q.method === 'session.new')
    assert.equal(creations.length, 1)
    const submissions = frames.filter(q => q.method === 'session.submit')
    assert.equal(submissions.length, 1)
    assert.ok(submissions[0].params.operationId && submissions[0].params.routeId)
    assert.equal(submissions[0].params.routeId, creations[0].params.routeId)
    assert.match(submissions[0].params.text, /browser pi second$/)
    assert.equal(counts().filter(x => x.action === 'turn/start').length, 1)
    const user = page.locator('[data-role="user"]')
    assert.equal(await user.count(), 1)
    assert.match(await user.innerText(), /^# Conversation Handoff[\s\S]*browser codex first[\s\S]*fixture answer[\s\S]*## Current Request\s+browser pi second/)
    assert.equal(await page.getByTestId('segment-source').count(), 0)
    await shot(page, 'route-codex-pi-mobile')
    assert.deepEqual(errors, [])
  } finally { await browser.close(); await server.close() }
})

test('queued next retains its submitted route, can be cancelled, and never reaches native', async () => {
  const server = await serve(), browser = await launch()
  const conf = join(process.env.CODEX_HOME,'fixture.json')
  try {
    publishConfig(conf,JSON.stringify({holdTurn:true}))
    const queued = new Map()
    const { page, errors } = await open(browser,server.base,undefined,{
      onSocket: ws => ws.on('framereceived', f => {
        const {result,data} = JSON.parse(f.payload)
        for (const op of (result?.meta ?? data?.meta)?.pendingOperations ?? []) {
          if (op.state === 'queued') queued.set(op.operationId,op.routeId)
        }
      })
    })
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
  } finally { publishConfig(conf,'{}'); await browser.close(); await server.close() }
})

test('native denial before ACK; lost native reply survives reload without another send', async () => {
  const server = await serve(), browser = await launch()
  const conf = join(process.env.CODEX_HOME,'fixture.json')
  const journal = () => readFileSync(join(process.env.CODEX_HOME,'fixture-counts.jsonl'),'utf8').trim().split('\n').map(JSON.parse)
  try {
    publishConfig(conf,JSON.stringify({approvalBeforeAck:true,requests:['command']}))
    const { page, errors } = await open(browser,server.base)
    await page.getByTestId('model-button').click()
    await page.locator('[data-filter="cx"]').click()
    await page.locator('[data-backend="cx"][data-model="codex-fixture"]').click()
    await send(page,'request approval')
    await page.getByTestId('dialog-no').click()
    await page.getByTestId('extension-dialog').waitFor({state:'hidden'})
    // Answering hides the dialog optimistically before the RPC finishes and the
    // fake backend flushes its decision journal; wait for the native decision first.
    await poll(() => journal().some(x=>x.action==='command-denied' || x.action==='command-accepted'), 5000, 'expected native command approval decision')
    assert.equal(journal().filter(x=>x.action==='command-denied').length,1)
    assert.equal(journal().filter(x=>x.action==='command-accepted').length,0)
    // A denied turn pauses dependent inputs. Test lost delivery on a new
    // logical session, rather than implicitly draining that paused queue.
    await send(page,'/new')
    await page.getByTestId('model-button').click()
    await page.locator('[data-filter="cx"]').click()
    await page.locator('[data-backend="cx"][data-model="codex-fixture"]').click()
    publishConfig(conf,JSON.stringify({lostTurnAck:true,processLocalRun:true}))
    const before = journal().filter(x=>x.action==='turn/start').length
    await send(page,'uncertain write')
    // The local placeholder has a Check button too. Wait for daemon uncertainty.
    await page.getByRole('button',{name:/Acknowledge uncertainty/}).waitFor()
    await page.getByRole('button',{name:'Check receipt'}).waitFor()
    assert.equal(journal().filter(x=>x.action==='turn/start').length,before+1)
    const native = journal().filter(x=>x.action==='turn/start').length
    await page.reload()
    await page.getByRole('button',{name:'Check receipt'}).click()
    assert.equal(await page.getByTestId('composer-input').inputValue(),'')
    const calls = []
    // Listen on the reconnected socket, not the one closed by the reload.
    let finalSocket
    const owners = new Map()
    await observeRPC(page, server.base, ws => {
      finalSocket = ws
      ws.on('framesent', f => calls.push(JSON.parse(f.payload)))
      ws.on('framereceived', f => {
        const { result, data } = JSON.parse(f.payload)
        const meta = result?.meta ?? data?.meta
        for (const op of meta?.pendingOperations ?? []) owners.set(op.operationId,meta.logicalId)
      })
    })
    await page.reload()
    const ack = page.getByRole('button',{name:/Acknowledge uncertainty/})
    await ack.click()
    await page.getByRole('button',{name:'Keep waiting'}).click()
    assert.equal(calls.filter(q => q.method==='operations.acknowledge').length,0)
    await ack.click()
    await page.getByText(/does not confirm delivery, unlock native history, resend input or resume the queue/).waitFor()
    publishConfig(conf,'{}') // a new writer can read the exited writer's thread
    const released = waitForReply(finalSocket, f => {
      const { event, data } = JSON.parse(f.payload)
      const meta = data?.meta
      const ackId = calls.find(q=>q.method==='operations.acknowledge')?.params.operationId
      return event === 'session.patch' && meta?.logicalId && meta.logicalId === owners.get(ackId) && !meta.switchState && !meta.pendingOperations?.length
    })
    await page.getByRole('button',{name:'Confirm end of waiting'}).click()
    await released
    await page.getByRole('button',{name:'Check receipt'}).waitFor({state:'hidden'})
    assert.equal(await page.getByTestId('composer-input').inputValue(),'')
    assert.equal(calls.filter(q => q.method==='operations.acknowledge').length,1)
    assert.equal(calls.filter(q => ['session.submit','session.resumePending','session.new'].includes(q.method)).length,0)
    const response = waitForReply(finalSocket, f => {
      const reply = JSON.parse(f.payload)
      return calls.some(q => q.method === 'session.submit' && q.id === reply.id)
    })
    await send(page,'new explicit request')
    const { result, error } = JSON.parse((await response).payload)
    assert.equal(error, undefined)
    assert.ok(['accepted','completed'].includes(result.state),result.state)
    await page.getByRole('button',{name:'Check receipt'}).waitFor({state:'hidden'})
    assert.equal(await page.getByTestId('composer-input').inputValue(),'')
    assert.deepEqual(calls.filter(q=>q.method==='session.submit').map(q=>q.params.text),['new explicit request'])
    const starts = journal().filter(x=>x.action==='turn/start')
    assert.equal(starts.length,native+1)
    const last = starts.at(-1)
    assert.equal(last.thread,starts.at(-2).thread)
    const thread = JSON.parse(readFileSync(join(process.env.CODEX_HOME,'fixture-threads',last.thread+'.json'),'utf8'))
    const turn = thread.turns.find(t=>t.id===last.turn)
    assert.deepEqual(turn.items.find(i=>i.type==='userMessage').content.map(p=>p.text),['new explicit request'])
    assert.deepEqual(errors,[])
  } finally { publishConfig(conf,'{}'); await browser.close(); await server.close() }
})

test('desktop handoffs copy public text once, keep native histories independent and allow approvals before ACK', async () => {
  const server = await serve(), browser = await launch(), conf = join(process.env.CODEX_HOME,'fixture.json')
  try {
    let original
    const { page, errors } = await open(browser,server.base,undefined,{
      onSocket: ws => ws.on('framereceived', f => { original ??= JSON.parse(f.payload).result?.session?.logicalId })
    })
    const select = async (backend,model) => {
      await page.getByTestId('model-button').click()
      await page.locator(`[data-filter="${backend}"]`).click()
      await page.locator(`[data-backend="${backend}"][data-model="${model}"]`).click()
    }
    const handoffTo = async (backend) => {
      await send(page, '/handoff')
      await page.locator(`[data-testid="handoff-choice"][data-backend="${backend}"]`).click()
      await page.waitForFunction(() => document.querySelector('[data-testid="composer-input"]')?.value.startsWith('# Conversation Handoff'))
      return page.getByTestId('composer-input').inputValue()
    }
    publishConfig(conf,JSON.stringify({requests:['command']}))
    await select('cx','codex-fixture'); await send(page,'first user task')
    await page.getByTestId('dialog-yes').click()
    await page.getByTestId('stop').waitFor({state:'hidden'})
    publishConfig(conf,'{}')
    const firstDraft = await handoffTo('pi')
    assert.equal(await page.getByText(/Start a separate blank session|另建空白会话/).count(), 0)
    assert.equal(await page.getByTestId('open-handoff-draft').count(), 0)
    assert.match(firstDraft, /^# Conversation Handoff[\s\S]*first user task[\s\S]*fixture answer[\s\S]*## Current Request\s*$/)
    assert.doesNotMatch(firstDraft, /fixture action|fixture output/)

    // Returning to the source session while New session has unsent text must prompt before overwriting.
    await page.getByTestId('session-entry').and(page.locator(`[title="${original}"]`)).click()
    await page.getByTestId('session-entry').and(page.locator(`[title="${original}"]`)).waitFor()
    await send(page, '/handoff')
    await page.locator('[data-testid="handoff-choice"][data-backend="pi"]').click()
    await page.getByTestId('confirm-cancel').waitFor()
    await page.getByTestId('confirm-cancel').click()
    assert.equal(await page.getByTestId('composer-input').inputValue(), '/handoff')
    await send(page, '/handoff')
    await page.locator('[data-testid="handoff-choice"][data-backend="pi"]').click()
    await page.getByTestId('confirm-yes').click()
    await page.waitForFunction(() => document.querySelector('[data-testid="composer-input"]')?.value.startsWith('# Conversation Handoff'))
    assert.equal(await page.getByText(/Start a separate blank session|另建空白会话/).count(), 0)
    assert.equal(await page.getByTestId('open-handoff-draft').count(), 0)
    await send(page, firstDraft + 'continue without tool output')
    const users = page.locator('[data-role="user"]')
    await users.filter({hasText:'continue without tool output'}).waitFor()
    assert.equal(await users.count(),1)
    const first = await users.innerText()
    assert.match(first,/^# Conversation Handoff[\s\S]*first user task[\s\S]*fixture answer[\s\S]*## Current Request\s+continue without tool output/)
    assert.doesNotMatch(first,/fixture action|fixture output/)
    await page.getByTestId('stop').waitFor({state:'hidden'})
    const journal = () => readFileSync(join(process.env.CODEX_HOME,'fixture-counts.jsonl'),'utf8').trim().split('\n').map(JSON.parse)
    const starts = () => journal().filter(x=>x.action==='turn/start')
    const old = starts().at(-1)
    const count = starts().length
    publishConfig(conf,JSON.stringify({approvalBeforeAck:true,requests:['command']}))
    const returnDraft = await handoffTo('cx')
    assert.equal(starts().length,count)
    assert.equal(returnDraft.match(/# Conversation Handoff/g)?.length, 1)
    await send(page, returnDraft + 'now return')
    await page.getByTestId('dialog-yes').click()
    await page.getByTestId('stop').waitFor({state:'hidden'})
    await users.filter({hasText:'now return'}).waitFor()
    assert.equal(starts().length,count+1)
    assert.notEqual(starts().at(-1).thread,old.thread)
    assert.equal((await users.innerText()).match(/# Conversation Handoff/g)?.length,1)
    assert.match(await users.innerText(),/first user task[\s\S]*continue without tool output[\s\S]*## Current Request\s+now return/)
    assert.equal(await page.getByTestId('segment-source').count(),0)
    const thread = JSON.parse(readFileSync(join(process.env.CODEX_HOME,'fixture-threads',old.thread+'.json'),'utf8'))
    assert.equal(thread.turns.length,1)
    assert.equal(thread.turns[0].items[0].content[0].text,'first user task')
    assert.ok(original)
    await page.getByTestId('session-entry').and(page.locator(`[title="${original}"]`)).click()
    await users.getByText('first user task',{exact:true}).waitFor()
    assert.doesNotMatch(await users.innerText(),/Conversation Handoff|now return/)
    assert.equal(starts().length,count+1)
    assert.deepEqual(errors,[])
  } finally { publishConfig(conf,'{}'); await browser.close(); await server.close() }
})

test('Codex fileChange shows the updated patch, completion and a safe unknown item after reload', async () => {
  const server = await serve(), browser = await launch()
  const conf = join(process.env.CODEX_HOME, 'fixture.json')
  try {
    publishConfig(conf, JSON.stringify({ requests: ['file'], patchBeforeRequest: true, opaqueFileResult: true }))
    const { page, errors } = await open(browser, server.base)
    page.setDefaultTimeout(8000)
    await page.getByTestId('model-button').click()
    await page.locator('[data-filter="cx"]').click()
    await page.locator('[data-backend="cx"][data-model="codex-fixture"]').click()
    await send(page, 'inspect native file patch')
    const card = page.locator('[data-testid="tool-card"][data-tool="fileChange"]')
    await page.getByTestId('dialog-yes').waitFor()
    await card.filter({ hasText: 'updated.txt' }).waitFor()
    assert.doesNotMatch(await card.innerText(), /example.txt|Changes applied/)
    await page.getByTestId('dialog-yes').click()
    await page.getByText('fixture answer', { exact: true }).waitFor()
    for (const reload of [false, true]) {
      if (reload) await page.reload()
      await page.getByText('[unsupported Codex item] · futureFileMeta · 3/4', { exact: true }).waitFor()
      assert.doesNotMatch(await page.locator('body').innerText(), /PRIVATE_OPAQUE_SENTINEL/)
      // The live preview can still be on its auto-close timer. Lazy details
      // are fetched only when the user explicitly opens the completed call.
      await page.locator('[data-tool="fileChange"][data-open="false"]').waitFor()
      await card.getByTestId('tool-toggle').click()
      const result = card.getByTestId('file-changes')
      await result.filter({ hasText: 'Changes applied' }).waitFor()
      assert.match(await result.innerText(), /updated.txt/)
      assert.match(await result.locator('[data-kind="-"]').innerText(), /fixture/)
      assert.match(await result.locator('[data-kind="+"]').innerText(), /updated/)
    }
    await card.getByTestId('tool-view').click()
    const detail = page.getByTestId('tool-detail')
    await detail.getByTestId('file-change').waitFor()
    assert.doesNotMatch(await detail.innerText(), /no output|no result/i)
    assert.deepEqual(errors, [])
  } finally { publishConfig(conf, '{}'); await browser.close(); await server.close() }
})
