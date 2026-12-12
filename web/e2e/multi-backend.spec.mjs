import { test } from 'node:test'
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { openSync, closeSync, renameSync, rmSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { launch, open, send, serve, shot } from './helpers.mjs'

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

test('mobile browser creates directly on Codex, reopens by ID and switches to Pi', async () => {
  const server = await serve()
  const browser = await launch()
  try {
    const { page, errors } = await open(browser, server.base, {width:390,height:844})
    const frames = []
    page.on('websocket', ws => ws.on('framesent', f => { const q = JSON.parse(f.payload); frames.push({method:q.method, params:q.params}) }))
    const input = page.getByTestId('composer-input')
    await page.getByTestId('model-button').click()
    await page.locator('[data-filter=""]').click()
    assert.ok(await page.locator('[data-backend="pi"]').count())
    assert.ok(await page.locator('[data-backend="cx"]').count())
    await shot(page, 'route-filter-all')
    await page.locator('[data-filter="cx"]').click()
    assert.equal(await page.locator('[data-backend="pi"]').count(), 0)
    await page.emulateMedia({ colorScheme: 'dark' })
    await page.locator('[data-level="high"]').click()
    await page.locator('[data-level="high"][aria-pressed="true"]').waitFor()
    await page.waitForTimeout(250) // settle theme and pill transitions before the shot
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
    assert.ok(frames.some(q=>q.method==='client.enableFeatures'))
    assert.ok(frames.some(q=>q.method==='session.open' && q.params.logicalId && !q.params.file))
    assert.ok(!frames.some(q=>q.method==='session.submit'))
    await page.getByTestId('model-button').click()
    await page.locator('[data-filter="pi"]').click()
    await page.locator('[data-backend="pi"][data-model="fixture-model"]').click()
    await send(page,'browser pi second')
    await page.locator('[data-role="user"]').filter({hasText:'browser pi second'}).waitFor({timeout:15000})
    assert.ok(frames.some(q=>q.method==='session.selectRoute'))
    assert.equal(frames.filter(q=>q.method==='session.submit').length,1)
    assert.equal(counts().filter(x=>x.action==='turn/start').length,1)
    const boundary = page.getByTestId('segment-source').filter({hasText:'pi'})
    await boundary.filter({hasText:'First use of target · Included 2 (#1–2) · No omissions in this handoff'}).waitFor()
    await shot(page,'route-codex-pi-mobile')
    assert.deepEqual(errors,[])
  } finally { await browser.close(); await server.close() }
})

test('queued next retains its submitted route, can be cancelled, and never reaches native', async () => {
  const server = await serve(), browser = await launch()
  const conf = join(process.env.CODEX_HOME,'fixture.json')
  try {
    publishConfig(conf,JSON.stringify({holdTurn:true}))
    const { page, errors } = await open(browser,server.base)
    await page.getByTestId('model-button').click()
    await page.locator('[data-filter="cx"]').click()
    await page.locator('[data-backend="cx"][data-model="codex-fixture"]').click()
    await send(page,'hold this turn')
    await page.getByTestId('stop').waitFor()
    await page.getByTestId('composer-input').fill('queue then cancel')
    await page.getByRole('button',{name:'Next',exact:true}).click()
    await page.getByText(/Queued · cx · codex-fixture/).first().waitFor()
    await page.getByTestId('model-button').click()
    await page.locator('[data-filter="pi"]').click()
    await page.locator('[data-backend="pi"][data-model="fixture-model"]').click()
    await page.getByText(/Queued · cx · codex-fixture/).first().waitFor()
    await page.reload() // operation ID and author's unsent text survive; no queue replay
    await page.getByText(/Queued · cx · codex-fixture/).first().waitFor()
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
    page.on('websocket', ws => {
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
    const released = finalSocket.waitForEvent('framereceived', {timeout:15000, predicate: f => {
      const { event, data } = JSON.parse(f.payload)
      const meta = data?.meta
      const ackId = calls.find(q=>q.method==='operations.acknowledge')?.params.operationId
      return event === 'session.patch' && meta?.logicalId && meta.logicalId === owners.get(ackId) && !meta.switchState && !meta.pendingOperations?.length
    }})
    await page.getByRole('button',{name:'Confirm end of waiting'}).click()
    await released
    await page.getByRole('button',{name:'Check receipt'}).waitFor({state:'hidden'})
    assert.equal(await page.getByTestId('composer-input').inputValue(),'')
    assert.equal(calls.filter(q => q.method==='operations.acknowledge').length,1)
    assert.equal(calls.filter(q => ['session.submit','session.resumePending','session.new'].includes(q.method)).length,0)
    const response = finalSocket.waitForEvent('framereceived', f => {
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

test('source dividers distinguish an omitted tool from unverifiable readback', async () => {
  const server = await serve(), browser = await launch(), conf = join(process.env.CODEX_HOME,'fixture.json')
  try {
    const { page, errors } = await open(browser,server.base)
    const select = async (backend,model) => {
      await page.getByTestId('model-button').click()
      await page.locator(`[data-filter="${backend}"]`).click()
      await page.locator(`[data-backend="${backend}"][data-model="${model}"]`).click()
    }
    publishConfig(conf,JSON.stringify({requests:['command']}))
    await select('cx','codex-fixture'); await send(page,'first user task')
    await page.getByTestId('dialog-yes').click()
    await page.getByTestId('stop').waitFor({state:'hidden'})
    publishConfig(conf,'{}')
    await select('pi','fixture-model'); await send(page,'continue without tool output')
    const source = page.getByTestId('segment-source')
    await source.filter({hasText:'First use of target'}).filter({hasText:/Included .*Omitted 1 \(#2\)/}).waitFor()
    // Return to a previously verified target. Only this new delta is reported.
    await select('cx','codex-fixture'); await send(page,'now return')
    await source.filter({hasText:'Target reused'}).waitFor()
    await send(page,'/new'); await select('pi','fixture-model'); await send(page,'independent source')
    await page.locator('[data-role="user"]').filter({hasText:'independent source'}).waitFor()
    publishConfig(conf,JSON.stringify({mismatchedStreamInput:true}))
    await select('cx','codex-fixture'); await send(page,'cannot attest this input')
    const unknown = source.filter({hasText:'Handoff awaiting verification'})
    await unknown.waitFor(); assert.doesNotMatch(await unknown.innerText(),/Included|Omitted|reused|First use/)
    assert.doesNotMatch(await page.locator('body').innerText(),/UNVERIFIED_INPUT_SENTINEL/)
    assert.deepEqual(errors,[])
  } finally { publishConfig(conf,'{}'); await browser.close(); await server.close() }
})
