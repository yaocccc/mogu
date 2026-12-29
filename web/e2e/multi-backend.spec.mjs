import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { browserFixture, poll, send, shot, waitForPalette } from './helpers.mjs'
import { configure, home, journal } from './codex-fixture.mjs'
import { observeRPC } from './rpc.mjs'

const site = browserFixture()

test('backend tools keep instance exclusions separate and refresh across clients', async t => {
  const desktop = await site.open()
  t.after(() => desktop.context.close())
  const mobile = await site.open({ width: 390, height: 844 }, { locale: 'zh-CN' })
  t.after(() => mobile.context.close())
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
})

test('subagent profiles sync across desktop and mobile without starting a session', async t => {
  const desktop = await site.open()
  t.after(() => desktop.context.close())
  const mobile = await site.open({ width: 390, height: 844 }, { locale: 'zh-CN' })
  t.after(() => mobile.context.close())
  const panels = []
  const starts = () => journal().filter(x => x.action === 'turn/start').length
  const initial = starts()
  for (const { page } of [desktop, mobile]) {
    await send(page, '/setting delegates')
    const panel = page.locator('[data-section="delegates"]')
    await panel.getByRole('button').waitFor()
    panels.push(panel)
  }
  const [left, right] = panels
  await left.getByRole('button').click()
  await left.locator('[name="name"]').fill('review')
  await left.locator('[name="description"]').fill('Check my changes')
  await left.locator('[name="backend"]').selectOption('cx')
  await left.locator('[name="thinking"]').selectOption('high')
  await left.locator('button[type="submit"]').click()
  await right.getByText('review', { exact: true }).waitFor()
  assert.match(await right.locator('li').innerText(), /cx · .*codex-fixture · high/)
  await right.locator('li button').first().click()
  await right.locator('[name="backend"]').selectOption('pi')
  assert.equal(await right.locator('[name="thinking"]').inputValue(), '')
  assert.ok(await right.evaluate(el => el.scrollWidth <= el.clientWidth))
  await shot(mobile.page, 'delegates-mobile')
  await right.locator('button[type="submit"]').click()
  await left.locator('li').filter({ hasText: 'pi · ' }).waitFor()
  await left.locator('li button').last().click()
  await desktop.page.getByTestId('confirm-yes').click()
  await right.locator('li').waitFor({ state: 'detached' })
  for (const { page } of [desktop, mobile]) {
    const panel = page.getByRole('tabpanel')
    const width = await panel.evaluate(el => el.clientWidth)
    await page.getByTestId('settings-tab-appearance').click()
    assert.equal(await panel.evaluate(el => el.clientWidth), width)
  }
  assert.equal(starts(), initial)
  assert.deepEqual([...desktop.errors, ...mobile.errors], [])
})

test('mobile browser creates directly on Codex, reopens by ID and switches to Pi', async t => {
  const { context, page, errors } = await site.open({ width: 390, height: 844 })
  t.after(() => context.close())
  const frames = []
  await observeRPC(page, site.base, ws => ws.on('framesent', f => { const q = JSON.parse(f.payload); frames.push({method:q.method, params:q.params}) }))
  const input = page.getByTestId('composer-input')
  await input.click()
  await page.getByTestId('model-button').click()
  await page.locator('[data-filter=""][aria-pressed="true"]').waitFor()
  assert.ok(await page.locator('[data-backend="pi"]').count())
  assert.ok(await page.locator('[data-backend="cx"]').count())
  await shot(page, 'route-filter-all')
  await page.locator('[data-filter="cx"]').click()
  assert.equal(await page.locator('[data-backend="pi"]').count(), 0)
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.getByTestId('model-panel').getByRole('slider').press('End')
  await page.getByTestId('thinking-levels').locator('input[aria-valuetext="high"]').waitFor()
  await waitForPalette(page, 'dark')
  await shot(page, 'route-filter-codex-dark')
  await page.locator('[data-backend="cx"][data-model="codex-fixture"]').click()
  await page.getByTestId('model-button').click()
  await page.locator('[data-filter=""][aria-pressed="true"]').waitFor()
  assert.ok(await page.locator('[data-backend="pi"]').count())
  await page.keyboard.press('Escape')
  await send(page, 'browser codex first')
  await page.locator('[data-role="user"]').filter({hasText:'browser codex first'}).waitFor({timeout:15000})
  // Rendering a submitted user row does not imply a native reply or an
  // idle writer. Reload a completed turn, not an optimistic draft.
  await page.locator('[data-role="reply"]').filter({ hasText: 'fixture answer' }).waitFor({ timeout: 15000 })
  await page.getByTestId('stop').waitFor({ state: 'hidden' })
  assert.equal(journal().filter(x => x.action === 'turn/start').length,1)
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
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write'], { origin: site.base })
  await page.getByTestId('header-menu').click()
  await page.getByTestId('header-menu-copy-cwd').waitFor()
  assert.equal(await page.getByTestId('header-menu-copy-file').count(), 0)
  const copyID = page.getByTestId('header-menu-copy-id')
  assert.equal(await copyID.count(), 1)
  await copyID.click()
  await poll(async () => await page.evaluate(() => navigator.clipboard.readText()) === restored, 3000, 'expected the logical session ID')
  await input.click()
  await page.getByTestId('model-button').click()
  await page.getByTestId('model-panel').getByRole('heading', { name: 'Model', exact: true }).waitFor()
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
  assert.equal(journal().filter(x => x.action === 'turn/start').length, 1)
  const prepared = await input.inputValue()
  assert.match(prepared, /^# Conversation Handoff[\s\S]*browser codex first[\s\S]*fixture answer[\s\S]*## Current Request\s*$/)
  // After reload the draft can appear before its target model catalog.
  await page.getByTestId('model-name').filter({ hasText: 'fixture-model' }).waitFor()
  await page.locator('[data-testid="send"]:enabled').waitFor()
  await send(page, prepared + 'browser pi second')
  try {
    await page.locator('[data-role="user"]').filter({hasText:'browser pi second'}).waitFor({timeout:15000})
  } catch (err) {
    t.diagnostic('Handoff methods since reload: ' + frames.map(q => q.method).join(', '))
    throw err
  }
  const creations = frames.filter(q => q.method === 'session.new')
  assert.equal(creations.length, 1)
  const submissions = frames.filter(q => q.method === 'session.submit')
  assert.equal(submissions.length, 1)
  assert.ok(submissions[0].params.operationId && submissions[0].params.routeId)
  assert.equal(submissions[0].params.routeId, creations[0].params.routeId)
  assert.match(submissions[0].params.text, /browser pi second$/)
  assert.equal(journal().filter(x => x.action === 'turn/start').length, 1)
  const user = page.locator('[data-role="user"]')
  assert.equal(await user.count(), 1)
  assert.match(await user.innerText(), /^# Conversation Handoff[\s\S]*browser codex first[\s\S]*fixture answer[\s\S]*## Current Request\s+browser pi second/)
  assert.equal(await page.getByTestId('segment-source').count(), 0)
  await shot(page, 'route-codex-pi-mobile')
  assert.deepEqual(errors, [])
})

test('native denial before ACK; lost native reply warns once without replay on reload', async t => {
  try {
    configure({approvalBeforeAck:true,requests:['command']})
    const { context, page, errors } = await site.open()
    t.after(() => context.close())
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
    // Observe both the original send and recovery on the next connection.
    const calls = []
    const subscriptions = new Set()
    const unknown = new Map()
    await observeRPC(page, site.base, ws => {
      ws.on('framesent', f => calls.push(JSON.parse(f.payload)))
      ws.on('framereceived', f => {
        const { id, result, data } = JSON.parse(f.payload)
        if (result?.meta && calls.some(q => q.method === 'session.subscribe' && q.id === id)) subscriptions.add(result.meta.logicalId)
        const meta = result?.meta ?? data?.meta
        for (const op of [result, data, ...(meta?.pendingOperations ?? [])]) {
          if (op?.operationId && (op.state === 'unknown' || op.state === 'acknowledged' || op.reason === 'terminal_unknown')) {
            unknown.set(op.operationId, op.logicalId)
          }
        }
      })
    })
    await page.reload()
    // Isolate lost delivery from the previous denied turn.
    await send(page,'/new')
    await page.getByTestId('model-button').click()
    await page.locator('[data-filter="cx"]').click()
    await page.locator('[data-backend="cx"][data-model="codex-fixture"]').click()
    configure({lostTurnAck:true})
    const before = journal().filter(x=>x.action==='turn/start').length
    await send(page,'uncertain write')
    const submit = () => calls.find(q => q.method === 'session.submit')
    await poll(() => unknown.has(submit()?.params.operationId), 15000, 'expected an unknown send')
    const warning = page.getByTestId('toasts').getByText('Delivery unknown · draft restored · not retried')
    const controls = page.getByRole('button',{name:/Check receipt|Acknowledge uncertainty|Confirm end of waiting|Keep waiting/})
    await warning.waitFor()
    assert.equal(await warning.count(),1)
    assert.equal(await controls.count(),0)
    assert.equal(await page.getByTestId('composer-input').inputValue(),'uncertain write')
    await warning.waitFor({state:'hidden'})
    assert.equal(await page.getByText('Delivery unknown · draft restored · not retried').count(),0)
    const beforeReload = calls.length
    const logicalId = unknown.get(submit().params.operationId)
    assert.ok(logicalId)
    subscriptions.clear()
    await page.reload()
    await poll(() => subscriptions.has(logicalId), 15000, 'expected the session to reopen')
    assert.equal(await page.getByTestId('composer-input').inputValue(),'uncertain write')
    assert.equal(await page.getByText('Delivery unknown · draft restored · not retried').count(),0)
    assert.equal(await controls.count(),0)
    assert.equal(calls.filter(q => q.method === 'operations.acknowledge').length,0)
    assert.deepEqual(calls.filter(q => q.method === 'session.submit').map(q => q.params.text),['uncertain write'])
    assert.equal(calls.slice(beforeReload).filter(q => q.method === 'session.new').length,0)
    assert.equal(journal().filter(x=>x.action==='turn/start').length,before+1)
    assert.deepEqual(errors,[])
  } finally { configure({}) }
})

test('desktop handoffs copy public text once, keep native histories independent and allow approvals before ACK', async t => {
  try {
    let original
    const { context, page, errors } = await site.open(undefined,{
      onSocket: ws => ws.on('framereceived', f => { original ??= JSON.parse(f.payload).result?.session?.logicalId })
    })
    t.after(() => context.close())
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
    configure({requests:['command']})
    await select('cx','codex-fixture'); await send(page,'first user task')
    await page.getByTestId('dialog-yes').click()
    await page.getByTestId('stop').waitFor({state:'hidden'})
    configure({})
    const firstDraft = await handoffTo('pi')
    assert.equal(await page.getByText(/Start a separate blank session|另建空白会话/).count(), 0)
    assert.equal(await page.getByTestId('open-handoff-draft').count(), 0)
    assert.match(firstDraft, /^# Conversation Handoff[\s\S]*first user task[\s\S]*fixture answer[\s\S]*## Current Request\s*$/)
    assert.doesNotMatch(firstDraft, /fixture action|fixture output/)

    // Returning to the source session while New session has unsent text must prompt before overwriting.
    const originalEntry = page.getByTestId('active-entry').and(page.locator(`[title="${original}"]`))
    await originalEntry.click()
    await originalEntry.and(page.locator('[aria-current="page"]')).waitFor()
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
    const starts = () => journal().filter(x=>x.action==='turn/start')
    const old = starts().at(-1)
    const count = starts().length
    configure({approvalBeforeAck:true,requests:['command']})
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
    const thread = JSON.parse(readFileSync(join(home,'fixture-threads',old.thread+'.json'),'utf8'))
    assert.equal(thread.turns.length,1)
    assert.equal(thread.turns[0].items[0].content[0].text,'first user task')
    assert.ok(original)
    await originalEntry.click()
    await users.getByText('first user task',{exact:true}).waitFor()
    assert.doesNotMatch(await users.innerText(),/Conversation Handoff|now return/)
    assert.equal(starts().length,count+1)
    assert.deepEqual(errors,[])
  } finally { configure({}) }
})

test('Codex fileChange shows the updated patch, completion and a safe unknown item after reload', async t => {
  try {
    configure({ requests: ['file'], patchBeforeRequest: true, opaqueFileResult: true })
    const { context, page, errors } = await site.open()
    t.after(() => context.close())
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
  } finally { configure({}) }
})
