import { test } from 'node:test'
import assert from 'node:assert/strict'
import { launch, open, send, serve, shot } from '../../../web/e2e/helpers.mjs'
import { terminal, until } from '../cross-client-pty.mjs'

test('a remote handoff preserves the browser tab, reading anchor and unsent text and image together', async () => {
  const server = await serve()
  let browser, tui
  try {
    browser = await launch()
    const writes = []
    let target
    const { page, errors } = await open(browser, server.base, {width:1080,height:700}, {
      onSocket: ws => ws.on('framesent', f => {
        const {method,params} = JSON.parse(f.payload)
        if (method === 'session.submit') writes.push(1)
        if (method === 'session.open') target = params.logicalId
      })
    })
    page.setDefaultTimeout(15000)
    const select = async (backend,model) => {
      await page.getByTestId('model-button').click()
      await page.locator(`[data-filter="${backend}"]`).click()
      await page.locator(`[data-backend="${backend}"][data-model="${model}"]`).click()
    }
    await select('pi','fixture-model'); await send(page,'anchor-journey')
    await page.getByText('Fixture prompt completed',{exact:true}).first().waitFor()
    const long = 'Reading anchor: ' + 'a line in the retained paragraph. '.repeat(128)
    await send(page,long)
    await page.getByText('Fixture prompt completed',{exact:true}).nth(1).waitFor()
    await send(page, '/handoff')
    await page.locator('[data-testid="handoff-choice"][data-backend="cx"]').click()
    await page.waitForFunction(() => document.querySelector('[data-testid="composer-input"]')?.value.startsWith('# Conversation Handoff'))
    const prepared = await page.getByTestId('composer-input').inputValue()
    await send(page, prepared + 'first transition')
    await page.getByText('fixture answer',{exact:true}).waitFor()
    tui = terminal(); await tui.wait(/Create project/i); await tui.keys('\r')
    await until(tui.screen,v=>!v.includes('Create project'),'project ready')
    await tui.resume(target)
    await tui.wait(/fixture answer/)
    const draft = 'still editing; not for either backend'
    const data = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=='
    await page.getByTestId('file-input').setInputFiles({name:'local-only.png',mimeType:'image/png',buffer:Buffer.from(data,'base64')})
    const attachment = page.getByTestId('attachments').getByRole('img',{name:'local-only.png'})
    await attachment.waitFor(); await page.getByTestId('composer-input').fill(draft)
    const active = await page.locator('[data-testid="active-entry"][data-active="true"]').elementHandle()
    const pane = page.getByTestId('transcript')
    const anchor = pane.locator('[data-role="user"]').filter({hasText:'Reading anchor:'})
    const id = await anchor.getAttribute('data-id')
    // Track the position of the same native message through a remote handoff.
    await pane.hover(); await page.mouse.wheel(0,-350)
    await page.getByTestId('latest').waitFor()
    await pane.evaluate(el => { const item = [...el.querySelectorAll('[data-role="user"]')].find(n=>n.textContent.includes('Reading anchor:')); el.scrollTop += item.getBoundingClientRect().top-el.getBoundingClientRect().top+40 })
    await page.getByTestId('latest').waitFor()
    const geometry = () => pane.evaluate((el,id)=>({top:el.scrollTop, y:el.querySelector(`[data-id="${id}"]`).getBoundingClientRect().top-el.getBoundingClientRect().top}), id)
    const before = await geometry(); assert.ok(before.top>0 && before.y<0)
    await tui.handoff('pi')
    assert.match(await page.getByTestId('model-name').innerText(),/codex-fixture/)
    await tui.keys('third session from terminal\r')
    await tui.wait(/third session from terminal[\s\S]+Fixture prompt completed/)
    assert.match(await page.getByTestId('model-name').innerText(),/codex-fixture/)
    assert.equal(await page.getByTestId('segment-source').count(),0)
    assert.equal(await pane.locator('[data-role="user"]').count(),1)
    assert.doesNotMatch(await anchor.innerText(),/third session from terminal/)
    assert.deepEqual(await geometry(),before)
    assert.ok(await active.evaluate(el=>el.isConnected && el.getAttribute('aria-current')==='page'))
    assert.equal(await page.getByTestId('composer-input').inputValue(),draft)
    assert.equal(await attachment.getAttribute('src'),'data:image/png;base64,'+data)
    assert.equal(writes.length,3); assert.deepEqual(errors,[])
    await shot(page,'retained-draft-anchor'); await tui.save('retention-peer')
  } finally { await tui?.close(); await browser?.close(); await server.close() }
})
