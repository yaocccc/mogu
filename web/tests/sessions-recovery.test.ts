import { describe, expect, it, vi } from 'vitest'
import { Methods } from '@/protocol/types'
import { type FakeSocket, flush, info, snapshot, startTestDaemon } from './helpers'
import { storageKey } from '@/lib/storage'
import { URL, setup, route, preview, routedMeta, declareModels, routeSetup, mountRouteStatus } from './sessions-helpers'

describe('routed operation recovery', () => {
  it('drops a persisted acknowledged receipt and submits a fresh ID', async () => {
    localStorage.clear()
    localStorage.setItem(storageKey('daemon',URL,'views:v3'),JSON.stringify({v:3,drafts:{
      'logical:L':{draft:'new',at:1,receipt:{operationId:'old',logicalId:'L',state:'acknowledged'}}
    }}))
    const {tab,store,reply,submitId} = await routeSetup({}, { keepStorage: true })
    expect(tab.receipt).toBeUndefined()
    expect(tab.draft).toBe('new')
    const sent = store.send(tab.id,tab.draft)
    const id = submitId()
    expect(id).not.toBe('old')
    await reply(Methods.SessionSubmit,{operationId:id,logicalId:'L',state:'completed'})
    expect(await sent).toBe(true)
  })

  it.each([['r','r'],['absent','a'],[undefined,'a']] as const)('uses the saved model or first available route without staging (%s)',async (preferred,expected) => {
    const env = await setup()
    const { loadPref, savePref } = await import('@/stores/prefs')
    if (preferred) savePref('lastRoute', preferred, 'daemon')
    const tab = env.store.newDraft('/p')
    await declareModels(tab, [{ ...route, backendId: 'pi', backendName: 'Pi', routeId: 'a' }, route])
    const sent = env.store.send(tab.id,'first')
    expect(env.pending(Methods.ModelsPreview)).toBeUndefined()
    expect(env.pending(Methods.SessionNew)?.params).toMatchObject({routeId:expected,thinking:'high'})
    await env.fail(Methods.SessionNew,'bad_request')
    expect(tab.staged).toEqual({})
    expect(loadPref('lastRoute', undefined, 'daemon')).toBe(preferred)
    expect(await sent).toBe(false)
    expect(env.sock().methods()).not.toContain(Methods.SessionSubmit)
    expect(tab.draft).toBe('first')
  })

  it.each(['missing', 'unavailable'])('keeps the draft unchanged when a pinned route is %s despite an available alternative', async state => {
    const env = await setup()
    const tab = env.store.newDraft('/p')
    tab.staged = { routeId: route.routeId }
    const other = { ...route, backendId: 'pi', backendName: 'Pi', routeId: 'a', provider: 'p' }
    await declareModels(tab, state === 'missing' ? [other] : [other, { ...route, available: false }])
    const { watch } = await import('vue')
    const changed = vi.fn()
    tab.draft = 'private draft'
    const stop = watch(() => [tab.sending, tab.pending, tab.echoes.size, tab.draft], changed, { flush: 'sync' })
    const sent = env.store.send(tab.id,'private draft')
    stop()
    expect(changed).not.toHaveBeenCalled()
    expect(tab.receipt).toBeUndefined()
    expect(tab.staged.routeId).toBe(route.routeId)
    expect(env.pending(Methods.ModelsPreview)).toBeUndefined()
    expect(env.pending(Methods.SessionNew)).toBeUndefined()
    expect(env.sock().methods()).not.toContain(Methods.SessionSubmit)
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('private draft')
    const { ui } = await import('@/stores/ui')
    expect(ui.toasts.at(-1)?.text).toMatch(/Choose a model.*\/model|在 \/model 中选择模型/)
    expect(ui.toasts.at(-1)?.text).not.toContain('mogud doctor')
    expect(ui.toasts.at(-1)?.text).toBe((await import('@/stores/routes')).chooseModel())
  })

  it('keeps an unsent draft and gives diagnostics when no route is usable', async () => {
    const env = await setup()
    const tab = env.store.newDraft('/p')
    await declareModels(tab, [{ ...route, routeId: 'c', available: false }])
    const sent = env.store.send(tab.id, 'unsent')
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('unsent')
    expect(env.pending(Methods.SessionNew)).toBeUndefined()
    const { ui } = await import('@/stores/ui')
    expect(ui.toasts.at(-1)?.text).toMatch(/mogud doctor.*(?:configured backends|后端配置)/)
  })

  it('restores a Codex native speed without text after reload, submits it once and clears it on auto', async () => {
    const first = await routeSetup()
    const { rememberSpeed, preferredSpeed } = await import('@/stores/routes')
    rememberSpeed(route, 'fast')
    expect(preferredSpeed(route)).toBe('fast')
    await vi.advanceTimersByTimeAsync(300)
    first.connection.disconnect()
    const parked = await setup({}, true)
    expect(parked.store.tabByLogicalId('L')?.draft).toBe('')
    expect((await import('@/stores/routes')).preferredSpeed(route)).toBe('fast')
    // Restore through the sidebar rather than the previously viewed session.
    parked.store.newDraft()
    parked.connection.disconnect()
    const { tab, store, reply, submitId, pending, count } = await routeSetup({}, { keepStorage: true, cached: false })
    const { loadPreview, nativeSpeedRow } = await import('@/features/composer/state')
    const loading = loadPreview(tab)
    await reply(Methods.SessionModels, preview)
    await loading
    expect(tab.draft).toBe('')
    expect(nativeSpeedRow(tab)?.value).toBe('fast')
    const sent = store.send(tab.id, 'go')
    expect(pending(Methods.SessionSubmit)?.params).toMatchObject({ routeId: 'r', speed: 'fast' })
    await reply(Methods.SessionSubmit, { operationId: submitId(), logicalId: 'L', state: 'completed' })
    expect(await sent).toBe(true)
    expect(count()).toBe(1)
    nativeSpeedRow(tab)!.chooseNative!('auto')
    expect((await import('@/stores/routes')).preferredSpeed(route)).toBeUndefined()
  })

  it('keeps a saved speed on its own model and drops a level the catalog no longer offers', async () => {
    const { tab, store, submitId, pending, reply } = await routeSetup()
    const { rememberSpeed, preferredSpeed } = await import('@/stores/routes')
    const { composer, previewKey, nativeSpeedRow } = await import('@/features/composer/state')
    const other = { ...route, routeId: 'other', model: 'other' }
    rememberSpeed(other, 'fast')
    expect(preferredSpeed(other)).toBe('fast')
    const catalog = (model: typeof route) => {
      composer.previews[previewKey(tab)] = { current: { id: 'm' }, models: [], thinking: '', routes: [model, other] }
    }
    catalog(route)
    const sent = store.send(tab.id, 'go')
    expect((pending(Methods.SessionSubmit)?.params as { speed?: string }).speed).toBeUndefined()
    await reply(Methods.SessionSubmit, { operationId: submitId(), logicalId: 'L', state: 'completed' })
    expect(await sent).toBe(true)
    catalog({ ...route, speeds: [...route.speeds, 'ultrafast'] })
    nativeSpeedRow(tab)!.chooseNative!('ultrafast')
    expect(nativeSpeedRow(tab)?.value).toBe('ultrafast')
    catalog(route)
    expect(preferredSpeed(route)).toBeUndefined()
    expect(nativeSpeedRow(tab)?.value).toBe('auto')
  })

  it('preserves session draft age across unrelated saves and removes terminal-only records',async () => {
    const {tab,store,reply,submitId} = await routeSetup()
    const other = store.openSession({ session: 'h2', logicalId: 'L2', cwd: '/p' })!
    await reply(Methods.SessionSubscribe, snapshot('h2', 1, [], { logicalId: 'L2', activeRoute: 'r' }))
    store.setDraft(other.id,'keep me')
    await vi.advanceTimersByTimeAsync(300)
    const views = () => JSON.parse(localStorage.getItem(storageKey('daemon',URL,'views:v3'))!)
    const at = views().drafts['logical:L2'].at
    const sent = store.send(tab.id,'other')
    await reply(Methods.SessionSubmit,{operationId:submitId(),logicalId:'L',state:'completed'})
    await sent
    expect(views().drafts['logical:L2'].at).toBe(at)
    expect(views().drafts['logical:L']).toBeUndefined()
  })

  it('retains per-instance discovery across pages and localizes unavailable rows',async () => {
    const env = await setup()
    const {useSessionPages,availability} = await import('@/features/sidebar/list')
    const scope = (await import('vue')).effectScope()
    const list = scope.run(useSessionPages)!
    void list.start({cwd:'/p'})
    await env.reply(Methods.SessionsList,{sessions:[{availability:'missing'}],next:'next',total:2,discovery:[{instance:'pi',state:'scanning',scanning:true}]})
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    void list.more()
    await env.reply(Methods.SessionsList,{sessions:[{}],total:2,discovery:[{instance:'cx',state:'error',complete:false}]})
    const discovery = list.pages.value.flatMap(p=>p.discovery ?? [])
    expect(discovery.map(s=>s.instance)).toEqual(['pi','cx'])
    expect(discovery[1].complete).toBe(false)
    expect(availability(list.sessions.value[0].availability)).toMatch(/Native history missing|缺少原生历史/)
    scope.stop()
  })

  it.each([false,true])('refreshes a cold history picker in place and ignores stale pages (hidden=%s)',async hidden => {
    const {reply,sock,pending} = await setup() // no live sessions
    const {mount} = await import('@vue/test-utils')
    const {default:Dialog} = await import('@/features/sidebar/ResumeDialog.vue')
    const w = mount(Dialog,{props:{cwd:'/p'}})
    const row = {indexName:'\u001b[32mCold\u001b[0m\u202eCodex\u0085test',nativeName:'',title:'\u001b[32mCold\u001b[0m\u202eCodex\u0085test',logicalId:'logical-\u202eopaque',file:'',cwd:'/p'}
    try {
      if (hidden) {
        await reply(Methods.SessionsList,{sessions:[]})
        await w.get('[data-testid=resume-archived]').trigger('click')
      }
      await reply(Methods.SessionsList,{sessions:[row]})
      expect(w.get('[role=option]').text()).toContain('Cold Codex test')
      await w.get('[data-testid=resume-filter]').setValue('unrelated')
      await vi.advanceTimersByTimeAsync(180)
      expect(pending(Methods.SessionsList)?.params).toMatchObject({query:'unrelated'})
      await w.get('[data-testid=resume-filter]').setValue('cold')
      await vi.advanceTimersByTimeAsync(180)
      await reply(Methods.SessionsList,{sessions:[{...row,logicalId:'other',indexName:'unrelated',title:'unrelated'}]})
      expect(w.find('[role=option]').exists()).toBe(false)
      const params = {...(hidden ? { cwd: '' } : { projectCwd: '/p' }),limit:20,indexed:true,query:'cold',...(hidden?{hidden:true}:{})}
      expect(pending(Methods.SessionsList)?.params).toEqual(params)
      await reply(Methods.SessionsList,{sessions:[row]})
      expect(w.get('[role=option]').text()).toContain('Cold Codex test')
      // Another client removes the row from this scope, then restores it.
      sock().event('sessions.changed',{})
      await vi.advanceTimersByTimeAsync(200)
      expect(pending(Methods.SessionsList)?.params).toEqual(params)
      await reply(Methods.SessionsList,{sessions:[]})
      expect(w.find('[role=option]').exists()).toBe(false)
      const before = sock().sent.length
      sock().event('sessions.changed',{})
      await flush()
      sock().event('sessions.changed',{})
      await vi.advanceTimersByTimeAsync(200)
      const reqs = sock().sent.slice(before).filter(f=>f.method===Methods.SessionsList)
      expect(reqs.map(f=>f.params)).toEqual([params])
      sock().reply(reqs[0].id!,{sessions:[row]})
      await flush(10)
      expect(w.findAll('[role=option]')).toHaveLength(1)
      expect(w.get('[role=option]').text()).toContain('Cold Codex test')
      await w.get('[role=option]').trigger('mousedown')
      expect(pending(hidden?Methods.SessionsRestore:Methods.SessionOpen)?.params).toEqual({logicalId:row.logicalId})
    } finally { w.unmount() }
  })

  it.each(['', 'high'])('avoids a spurious current level for Codex with reported effort %s', async thinking => {
    const { tab, reply } = await routeSetup({ busy: true, model: { id: 'gpt-6.3-astra' }, thinking, activeThinking: 'high' }, { cached: false })
    const { mount } = await import('@vue/test-utils')
    const { default: Controls } = await import('@/features/composer/ModelControls.vue')
    const w = mount(Controls, { props: { tab } })
    try {
      const route = { routeId: 'r', model: 'gpt-6.3-astra', provider: 'codex', backendName: 'Codex', available: true, thinking: ['low', 'high'] }
      await reply(Methods.SessionModels, { current: {}, routes: [route] })
      expect(w.get('[data-testid="model-thinking"]').text()).toBe('high')
      expect(w.get('[data-testid="model-button"]').attributes('title')).not.toMatch(/当前|Current:|档位未知|unknown level/)
    } finally { w.unmount() }
  })

  it.each([
    ['not_accepted', [/not accepted|未被接受/]],
    ['unsupported_images', [/accepts images|支持图片/]],
    ['handoff_required', [/\/handoff/]],
  ] as const)('explains the submit refusal %s without retrying', async (reason, messages) => {
    const { store, tab, ui, reply, submitId, count } = await routeSetup()
    const sent = store.send(tab.id, 'continue')
    await reply(Methods.SessionSubmit, { operationId: submitId(), logicalId: 'L', notDelivered: true, state: 'failed', reason })
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('continue')
    expect(ui.ui.toasts).toHaveLength(1)
    expect(ui.ui.toasts[0].text).toMatch(/draft restored|草稿已恢复/)
    for (const message of messages) expect(ui.ui.toasts.at(-1)?.text).toMatch(message)
    expect(count()).toBe(1)
  })

  it('shows the next level on the button and both levels in its tooltip when they differ',async () => {
    const {tab,reply} = await routeSetup({busy:true,thinking:'low',activeThinking:'high'}, { cached: false })
    const {mount} = await import('@vue/test-utils')
    const {default:Controls} = await import('@/features/composer/ModelControls.vue')
    const w = mount(Controls,{props:{tab}})
    try {
      await reply(Methods.SessionModels,{current:{id:'m'},routes:[{routeId:'r',model:'m',backendName:'Pi',available:true,thinking:['low','high']}]})
      const button = w.get('[data-testid="model-button"]')
      expect(button.text()).not.toContain('low')
      expect(button.text()).toContain('high')
      expect(button.attributes('title')).toMatch(/high\n.*low/)
    } finally {w.unmount()}
  })

  it.each([false, true])('keeps an archived unread completion out of the sidebar after its writer leaves (receipt=%s)', async unresolved => {
    const { live, mountSidebar } = await import('./sidebar-helpers')
    const row = live('h', '/p/log', 'idle', { logicalId: 'L', indexName: 'Archived', title: 'Archived' })
    const { store, sock, reply, pending } = await setup({}, false, [{ ...row, phase: 'starting' }])
    const tab = store.tabByLogicalId('L')!
    store.setDraft(tab.id, 'unsent')
    const receipt = { logicalId: 'L', operationId: 'send', state: 'unknown' }
    if (unresolved) tab.receipt = receipt
    const sidebar = await mountSidebar()
    try {
      await reply(Methods.SessionsList, { sessions: [] })
      const listed = () => sidebar.find('[title="/p/log"]').exists()
      sock().event('sessions.live', { sessions: [row] })
      await flush()
      expect(tab.unread).toBe(true)
      expect(listed()).toBe(true)
      sock().event('sessions.live', { sessions: [{ ...row, hidden: true }] })
      await flush()
      expect(listed()).toBe(false)
      sock().event('sessions.live', { sessions: [] })
      await flush()
      expect(listed()).toBe(false)
      expect(sock().methods()).not.toContain(Methods.SessionClose)
      expect(sock().methods()).not.toContain(Methods.SessionAbort)

      // Simulate the picker opening the logical session after a restore.
      const restored = store.openSession({ logicalId: 'L' })!
      expect(pending(Methods.SessionOpen)?.params).toEqual({ logicalId: 'L' })
      if (unresolved) expect(restored.receipt).toEqual(receipt)
      await reply(Methods.SessionOpen, { session: { ...row, session: 'fresh' } })
      await reply(Methods.SessionSubscribe, snapshot('fresh', 1, [], {
        logicalId: 'L', file: row.file, pendingOperations: unresolved ? [receipt] : [],
      }))
      expect(listed()).toBe(true)
      expect(restored.phase).toBe('ready')
      expect(restored.draft).toBe('unsent')
      if (unresolved) expect(restored.receipt).toEqual(receipt)
      expect(store.activeTab.value).toBe(restored)
    } finally { sidebar.unmount() }
  })

  it('does not create a view or history entry for a hidden live session',async () => {
    const row = {session:'h',logicalId:'hidden-L',file:'',cwd:'/p',hidden:true}
    const {store} = await setup({},false,[row])
    expect(store.tabByLogicalId('hidden-L')).toBeUndefined()
    const {threadRows,unsavedLive} = await import('@/features/sidebar/history')
    const {daemon} = await import('@/stores/daemon')
    expect(unsavedLive(daemon.live)).toEqual([])
    expect(threadRows(daemon.live,daemon.live)).toEqual([])
    expect(threadRows(daemon.live,daemon.live,true)[0].summary.logicalId).toBe('hidden-L')
  })

  it('restores a rejected body once by operation ID, not by matching text or session focus', async () => {
    const { tab, store, sock, reply, submitId, count } = await routeSetup({ busy: true })
    const send = async () => {
      const sent = store.send(tab.id, 'same')
      const op = { logicalId: 'L', operationId: submitId(), state: 'send_attempting', seq: 1 }
      await reply(Methods.SessionSubmit, op)
      expect(await sent).toBe(true)
      return op
    }
    const first = await send()
    const second = await send()
    expect(second.operationId).not.toBe(first.operationId)
    const rejected = { ...first, notDelivered: true, state: 'failed', reason: 'not_accepted', seq: 2 }
    tab.draft = 'later'
    const { updateImages, editorImages } = await import('@/stores/attachments')
    updateImages(tab, [{ mimeType: 'image/png', data: 'AQID' }])
    sock().event('session.operationChanged', { ...rejected, logicalId: 'other' })
    expect(tab.draft).toBe('later')
    expect(editorImages[tab.id]).toHaveLength(1)
    sock().event('session.operationChanged', rejected)
    expect(tab.draft).toBe('same')
    expect(editorImages[tab.id]).toEqual([])
    expect(tab.receipt?.operationId).toBe(second.operationId)
    tab.draft = 'after rejection'
    sock().event('session.operationChanged', rejected)
    sock().event('session.operationChanged', { ...second, state: 'completed', seq: 3 })
    expect(tab.draft).toBe('after rejection')
    expect(count()).toBe(2)
  })

  it('keeps routine receipts out of the composer without losing stop state',async () => {
    const ops = ['accepted','send_attempting','registered'].map(state => ({logicalId:'L',operationId:'id-'+state,state}))
    const {tab,store} = await routeSetup({busy:true,switchState:'dispatching',pendingOperations:ops})
    const w = await mountRouteStatus(tab)
    try {
      expect(w.text()).not.toMatch(/id-|Check receipt|查询回执|Pending|待结算/)
      expect(w.text()).toBe('')
      expect(store.pendingOperations(tab)).toHaveLength(3)
    } finally {w.unmount()}
  })

  it.each(['preparing','dispatching','blocked',undefined])('keeps remote unknown operations silent and out of the composer (%s)',async switchState => {
    const a = {logicalId:'L',operationId:'A',state:'unknown'}
    const b = {...a,operationId:'B'}
    const {tab,pending,ui,sock} = await routeSetup({switchState,pendingOperations:[a,b]})
    const w = await mountRouteStatus(tab)
    try {
      sock().event('session.operationChanged', {...a, state:'acknowledged'})
      await flush()
      expect(w.text()).toBe('')
      expect(w.find('button').exists()).toBe(false)
      expect(ui.ui.toasts).toHaveLength(0)
      expect(pending(Methods.OperationsGet)).toBeUndefined()
    } finally {w.unmount()}
  })

  it('explains unsupported image input and keeps the draft without retrying', async () => {
    const { tab, store, fail, count, ui } = await routeSetup()
    const sent = store.send(tab.id, 'look', { images: [{ mimeType: 'image/png', data: 'eA==' }] })
    await fail(Methods.SessionSubmit, 'unavailable', 'unsupported_images', undefined, true)
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('look')
    expect(ui.ui.toasts.at(-1)?.text).toMatch(/accepts images|支持图片/)
    expect(count()).toBe(1)
  })

  it.each(['registered', 'send_attempting'])('warns once when the last live receipt was %s and the result event was lost', async state => {
    const {tab, store, sock, submitId, fail, reply, ui, count} = await routeSetup()
    const sent = store.send(tab.id, 'first')
    const operationId = submitId()
    const op = {operationId, logicalId:'L', state, seq:state === 'registered' ? 1 : 3}
    if (state === 'registered') {
      sock().event('session.operationChanged', op)
      await flush()
      await fail(Methods.SessionSubmit, 'unknown', 'reconciliation_required')
      expect(await sent).toBe(false)
    } else {
      await reply(Methods.SessionSubmit, op)
      expect(await sent).toBe(true)
      const read = store.queryReceipt(tab, operationId)
      await reply(Methods.OperationsGet, {...op, state:'unknown', seq:4})
      await read
    }
    const warnings = () => ui.ui.toasts.filter(n => /not retried|未重发/.test(n.text))
    expect(warnings()).toHaveLength(1)
    sock().event('session.operationChanged', {...op, state:'acknowledged', seq:7})
    await flush()
    expect(warnings()).toHaveLength(1)
    expect(tab.draft).toBe('first')
    expect(count()).toBe(1)
  })

  it('keeps a post-write ledger error separate from pre-registration refusal', async () => {
    const { tab, store, fail, submitId, count, sock } = await routeSetup()
    const sent = store.send(tab.id, 'possibly delivered')
    const operationId = submitId()
    tab.draft = 'newer'
    await fail(Methods.SessionSubmit, 'unknown', 'reconciliation_required')
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('possibly delivered')
    store.setDraft(tab.id, 'newer')
    expect(tab.receipt?.operationId).toBe(operationId)
    sock().event('session.operationChanged', { logicalId: 'L', operationId, state: 'accepted', seq: 5 })
    await flush()
    expect(tab.draft).toBe('newer')
    expect(count()).toBe(1)
  })

  it('restores a pre-registration rejection and permits another explicit submit',async () => {
    const {tab,store,fail,reply,submitId,count,ui} = await routeSetup()
    const first = store.send(tab.id,'fresh')
    const old = submitId()
    await fail(Methods.SessionSubmit,'unavailable','reconciliation_required', undefined, true)
    expect(await first).toBe(false)
    expect(tab.receipt).toBeUndefined()
    expect(tab.draft).toBe('fresh')
    expect(ui.ui.toasts.at(-1)?.text).toMatch(/Write blocked|写入被阻止/)
    const retry = store.send(tab.id,tab.draft)
    expect(submitId()).not.toBe(old)
    await reply(Methods.SessionSubmit,{operationId:submitId(),logicalId:'L',state:'accepted'})
    expect(await retry).toBe(true)
    expect(count()).toBe(2)
  })

  it.each(['timeout','not_found','backend'])('sends a fresh input independently of an old receipt lookup (%s)', async outcome => {
    const {store,tab,reply,fail,submitId,pending,sock,ui} = await routeSetup()
    const first = store.send(tab.id,'old body')
    const old = submitId()
    await fail(Methods.SessionSubmit,'unknown')
    await first
    const sent = store.send(tab.id,'new body')
    expect(pending(Methods.OperationsGet)?.params).toEqual({operationId:old})
    expect(submitId()).not.toBe(old)
    await reply(Methods.SessionSubmit,{operationId:submitId(),logicalId:'L',state:'completed'})
    expect(await sent).toBe(true)
    if (outcome === 'timeout') await vi.advanceTimersByTimeAsync(46_000)
    else await fail(Methods.OperationsGet,outcome)
    if (outcome === 'not_found') expect(ui.ui.toasts).toHaveLength(1)
    else expect(ui.ui.toasts.at(-1)?.text).toMatch(/Receipt unavailable|回执不可用/)
    expect(sock().sent.filter(f=>f.method===Methods.SessionSubmit).map(f=>(f.params as {text:string}).text)).toEqual(['old body','new body'])
    expect(tab.draft).toBe('')
  })

  it.each(['timeout','unknown'])('warns once without a receipt control for an own submit with no reply or event (%s)', async outcome => {
    const {tab,store,reply,fail,submitId,pending,count,sock,ui} = await routeSetup()
    const w = await mountRouteStatus(tab)
    try {
      const sent = store.send(tab.id,'body')
      const id = submitId()
      await flush()
      expect(w.text()).toBe('') // an in-flight send keeps its working line only
      if (outcome === 'timeout') await vi.advanceTimersByTimeAsync(46_000)
      else await fail(Methods.SessionSubmit,'unknown')
      expect(await sent).toBe(false)
      await flush()
      expect(tab.sending).toBeFalsy()
      expect(store.pendingOperations(tab)).toEqual([]) // local receipt is not membership
      expect(tab.pendingIds?.has(id)).toBeFalsy()
      expect(pending(Methods.OperationsGet)).toBeUndefined() // no automatic poll
      expect(w.text()).toBe('')
      expect(w.find('button').exists()).toBe(false)
      expect(tab.draft).toBe('body')
      expect(ui.ui.toasts).toHaveLength(1)
      expect(ui.ui.toasts[0].text).toMatch(/Delivery unknown · draft restored · not retried|送达情况未知 · 草稿已恢复 · 未重发/)
      const op = {operationId:id,logicalId:'L',state:'unknown',seq:1}
      sock().event('session.operationChanged',op)
      const read = store.queryReceipt(tab,id)
      await reply(Methods.OperationsGet,op)
      await read
      sock().event('session.operationChanged',{...op,state:'acknowledged',seq:2})
      await flush()
      expect(ui.ui.toasts).toHaveLength(1)
      await vi.advanceTimersByTimeAsync(7_000)
      expect(ui.ui.toasts).toHaveLength(0)
      expect(w.text()).toBe('')
      expect(tab.receipt).toBeUndefined()
      expect(count()).toBe(1)
      expect(sock().methods()).not.toContain(Methods.OperationsAcknowledge)
    } finally { w.unmount() }
  })

  it.each(['close','disconnect'])('restores the in-flight draft on %s before the submitting view goes away', async action => {
    const {store,tab,connection,sock,count,ui} = await routeSetup()
    const composer = await import('@/features/composer/state')
    composer.installComposerState()
    const images = [{mimeType:'image/png',data:'AAAA'}]
    const sent = store.send(tab.id,'original',{images})
    const first = sock()
    expect(count()).toBe(1)
    if (action === 'close') store.closeSession(tab.id)
    else connection.disconnect()
    expect(ui.ui.toasts.filter(n => /Delivery unknown|送达情况未知/.test(n.text))).toHaveLength(1)
    if (action === 'disconnect') await startTestDaemon(connection,sock)
    else first.drop()
    expect(await sent).toBe(false)
    const origin = store.openSession({logicalId:'L',cwd:'/p'})!
    expect(origin.draft).toBe('original')
    expect(composer.attachmentsOf(origin.id)).toMatchObject(images)
    expect(first.methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
  })

  it('hides lookup misses and retires an unlisted submit on an authoritative snapshot', async () => {
    const {tab,store,reply,fail,submitId,count,ui} = await routeSetup()
    const w = await mountRouteStatus(tab)
    try {
      const first = store.send(tab.id,'lost')
      const a = submitId()
      await fail(Methods.SessionSubmit,'unknown')
      await first
      const lookup = store.queryReceipt(tab,a)
      await fail(Methods.OperationsGet,'not_found')
      await flush()
      await lookup
      expect(tab.receipt).toBeUndefined()
      expect(w.text()).toBe('')
      expect(w.find('button').exists()).toBe(false)
      expect(ui.ui.toasts).toHaveLength(1)
      // A second unanswered submit gets its own warning, but a resubscribe does not.
      const second = store.send(tab.id,'again')
      await fail(Methods.SessionSubmit,'unknown')
      await second
      await flush()
      expect(w.text()).toBe('')
      expect(w.text()).not.toContain(a)
      const sync = store.resubscribe(tab)
      await reply(Methods.SessionSubscribe,snapshot('h',8,[],{logicalId:'L',activeRoute:'r'}))
      await sync
      await flush()
      expect(w.text()).not.toMatch(/Delivery unknown|送达情况未知/)
      expect(tab.receipt).toBeUndefined()
      expect(tab.draft).toBe('again')
      expect(ui.ui.toasts).toHaveLength(2)
      expect(count()).toBe(2)
    } finally { w.unmount() }
  })

  it('replaces pending membership on resubscribe; a late lookup cannot resurrect a row', async () => {
    const remote = {operationId:'remote',logicalId:'L',state:'accepted',reason:'terminal_unknown',seq:5}
    const {tab,store,reply,submitId,sock} = await routeSetup({pendingOperations:[remote]})
    const w = await mountRouteStatus(tab)
    try {
      expect(w.text()).toBe('')
      const check = store.queryReceipt(tab,remote.operationId)
      const sync = store.resubscribe(tab)
      await reply(Methods.SessionSubscribe,snapshot('h',8,[],{logicalId:'L',activeRoute:'r'}))
      await sync
      await reply(Methods.OperationsGet,remote)
      await check
      sock().event('session.operationChanged',{...remote,state:'send_attempting',seq:2})
      sock().event('session.operationChanged',remote)
      await flush()
      expect(w.text()).not.toMatch(/Check receipt|查询回执/)
      expect(store.pendingOperations(tab)).toEqual([])
      const sent = store.send(tab.id,'after sync')
      await reply(Methods.SessionSubmit,{...remote,reason:undefined,operationId:submitId()})
      expect(await sent).toBe(true)
    } finally { w.unmount() }
  })

  it.each(['gap','overflow'])('offers a read-only retry after %s sync times out',async outcome => {
    const {tab,store,reply,sock,count} = await routeSetup()
    const {mount} = await import('@vue/test-utils')
    const {default:Header} = await import('@/shell/MainHeader.vue')
    const w = mount(Header,{global:{stubs:{HeaderMenu:true}}})
    try {
      sock().event('session.patch',{session:'h',revision:8})
      expect(tab.phase).toBe('subscribing')
      await flush()
      expect(w.find('[data-testid="tab-state"]').exists()).toBe(false)
      if (outcome === 'overflow') {
        for (let i=0; i<200; i++) sock().event('session.patch',{session:'h',revision:9+i})
        expect(store._bufferedPatches(tab.id)).toHaveLength(0)
        expect(tab.phase).toBe('subscribing')
        await reply(Methods.SessionSubscribe,snapshot('h',8,[],{logicalId:'L'}))
        await vi.advanceTimersByTimeAsync(1_000)
        expect(w.find('[data-testid="tab-state"]').exists()).toBe(false)
      }
      await vi.advanceTimersByTimeAsync(46_000)
      await flush()
      expect(store._bufferedPatches(tab.id)).toHaveLength(0)
      expect(tab.phase).toBe('sync-failed')
      // Account for the stale request in the fake server's reply queue.
      await reply(Methods.SessionSubscribe,snapshot('h',8,[],{logicalId:'L'}))
      await w.findAll('button').find(b=>/Retry sync|重新同步/.test(b.text()))!.trigger('click')
      await reply(Methods.SessionSubscribe,snapshot('h',210,[],{logicalId:'L'}))
      expect(tab.phase).toBe('ready')
      expect(count()).toBe(0)
    } finally { w.unmount() }
  })

  it('discards an overflowing replay and retries only after the outstanding subscription returns', async () => {
    const {tab, store, sock, reply, pending} = await routeSetup()
    const patch = (revision: number) => sock().event('session.patch', {session:'h', revision})
    patch(3)
    for (let i = 4; i <= 203; i++) patch(i)
    expect(store._bufferedPatches(tab.id)).toHaveLength(0)
    void store.resubscribe(tab)
    await vi.advanceTimersByTimeAsync(2_000)
    expect(sock().methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(2)
    await reply(Methods.SessionSubscribe, snapshot('h',3,[],{logicalId:'L'}))
    expect(tab.snapshot?.revision).toBe(1)
    expect(tab.phase).toBe('subscribing')
    expect(pending(Methods.SessionSubscribe)).toBeUndefined()
    await vi.advanceTimersByTimeAsync(1_000)
    patch(204)
    await reply(Methods.SessionSubscribe, snapshot('h',203,[],{logicalId:'L'}))
    expect(tab.snapshot?.revision).toBe(204)
    expect(tab.phase).toBe('ready')
  })

  it('backs off across replay gaps and window resets without resending unknown input', async () => {
    const {tab, store, sock, reply, fail, count, pending, submitId} = await routeSetup()
    const sent = store.send(tab.id, 'run once')
    const op = {operationId:submitId(), logicalId:'L', state:'unknown'}
    await fail(Methods.SessionSubmit,'unknown')
    expect(await sent).toBe(false)
    const snap = (rev: number) => snapshot('h',rev,[],{logicalId:'L', pendingOperations:[op]})
    sock().event('session.patch',{session:'h',revision:4})
    sock().event('session.patch',{session:'h',revision:6})
    await reply(Methods.SessionSubscribe,snap(4))
    expect(tab.phase).toBe('subscribing')
    expect(pending(Methods.SessionSubscribe)).toBeUndefined()
    await vi.advanceTimersByTimeAsync(250)
    sock().event('session.patch',{session:'h',revision:7,windowReset:true})
    await reply(Methods.SessionSubscribe,snap(6))
    await vi.advanceTimersByTimeAsync(250)
    expect(pending(Methods.SessionSubscribe)).toBeUndefined()
    await vi.advanceTimersByTimeAsync(250)
    await reply(Methods.SessionSubscribe,snap(7))
    expect(tab.phase).toBe('ready')
    expect(tab.snapshot?.revision).toBe(7)
    expect(store.pendingOperations(tab)).toEqual([op])
    expect(count()).toBe(1)
  })

  it('uses one subscription per window reset and replays the live suffix', async () => {
    const {tab, sock, reply} = await routeSetup()
    sock().event('session.patch',{session:'h',revision:2,windowReset:true})
    for (let revision=3; revision<=120; revision++) sock().event('session.patch',{session:'h',revision})
    await reply(Methods.SessionSubscribe,snapshot('h',5,[],{logicalId:'L'}))
    expect(tab.snapshot?.revision).toBe(120)
    sock().event('session.patch',{session:'h',revision:2,windowReset:true})
    await vi.advanceTimersByTimeAsync(5_000)
    expect(sock().methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(2)
    expect(tab.phase).toBe('ready')
  })

  it('coalesces a burst of live resets after a successful recovery', async () => {
    const {tab, sock, reply, pending} = await routeSetup()
    const reset = (revision: number) => sock().event('session.patch',{session:'h',revision,windowReset:true})
    reset(2)
    await reply(Methods.SessionSubscribe,snapshot('h',2,[],{logicalId:'L'}))
    for (let i = 3; i <= 200; i++) reset(i)
    expect(pending(Methods.SessionSubscribe)).toBeUndefined()
    await vi.advanceTimersByTimeAsync(250)
    await reply(Methods.SessionSubscribe,snapshot('h',200,[],{logicalId:'L'}))
    expect(tab.snapshot?.revision).toBe(200)
    expect(sock().methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(3)
  })

  it('waits for a superseded request before subscribing a replacement handle', async () => {
    const {tab, sock, reply} = await routeSetup()
    sock().event('session.patch',{session:'h',revision:3})
    sock().event('session.closed',{session:'h'})
    await reply(Methods.SessionOpen,{session:{session:'new',logicalId:'L'}})
    expect(sock().methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(2)
    await reply(Methods.SessionSubscribe,snapshot('h',3,[],{logicalId:'L'}))
    expect(tab.snapshot?.revision).toBe(1)
    await reply(Methods.SessionSubscribe,snapshot('new',4,[],{logicalId:'L'}))
    expect(tab.snapshot?.revision).toBe(4)
  })

  it.each(['permission_denied','history_too_large','identity'])('reports %s instead of retrying a broken replay', async error => {
    const {tab, sock, reply, fail, ui} = await routeSetup()
    sock().event('session.patch',{session:'h',revision:3})
    for (let revision=4; revision<=140; revision++) sock().event('session.patch',{session:'h',revision})
    if (error === 'identity') await reply(Methods.SessionSubscribe,snapshot('h',3,[],{logicalId:'other'}))
    else await fail(Methods.SessionSubscribe,error)
    expect(ui.ui.toasts.at(-1)?.text).toContain(error === 'identity' ? 'logical identity mismatch' : error)
    await vi.advanceTimersByTimeAsync(10_000)
    expect(tab.phase).toBe('sync-failed')
    expect(tab.snapshot?.revision).toBe(1)
    expect(sock().methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(2)
  })

  it('stops automatic recovery when the daemon closes an oversized subscription', async () => {
    const {tab, sock, reply, ui} = await routeSetup()
    sock().event('session.patch',{session:'h',revision:3})
    sock().event('session.patch',{session:'h',revision:5})
    await reply(Methods.SessionSubscribe,snapshot('h',3,[],{logicalId:'L'}))
    sock().event('session.closed',{session:'h',reason:'history_too_large'})
    expect(ui.ui.toasts.some(t => t.text.includes('history_too_large'))).toBe(true)
    await vi.advanceTimersByTimeAsync(5_000)
    expect(tab.phase).toBe('sync-failed')
    expect(tab.snapshot?.revision).toBe(1)
    expect(sock().methods()).not.toContain(Methods.SessionOpen)
    expect(sock().methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(2)
  })

  it.each(['close','disconnect','lost'])('cancels a pending replay retry on %s', async action => {
    const {tab, store, sock, reply, connection} = await routeSetup()
    const socket = sock()
    socket.event('session.patch',{session:'h',revision:3})
    socket.event('session.patch',{session:'h',revision:5})
    await reply(Methods.SessionSubscribe,snapshot('h',3,[],{logicalId:'L'}))
    expect(tab.phase).toBe('subscribing')
    if (action === 'close') store.closeSession(tab.id)
    else if (action === 'disconnect') {
      const before = vi.getTimerCount()
      connection.disconnect(true)
      expect(vi.getTimerCount()).toBeLessThan(before)
    } else {
      socket.event('session.closed',{session:'h'})
      await reply(Methods.SessionOpen,{session:{session:'new',logicalId:'L'}})
      await reply(Methods.SessionSubscribe,snapshot('new',1,[],{logicalId:'L'}))
      expect(tab.session).toBe('new')
    }
    await vi.advanceTimersByTimeAsync(5_000)
    expect(socket.sent.filter(f => f.method === Methods.SessionSubscribe && (f.params as {session:string}).session === 'h')).toHaveLength(2)
  })

  it('keeps daemon-reported uncertainty internal on a lookup miss', async () => {
    const op = {operationId:'known',logicalId:'L',state:'unknown',seq:2}
    const {store,tab,fail,sock,count,ui} = await routeSetup({pendingOperations:[op]})
    const lookup = store.queryReceipt(tab,op.operationId)
    await fail(Methods.OperationsGet,'not_found')
    await lookup
    expect(store.pendingOperations(tab)).toEqual([op])
    expect(ui.ui.toasts).toHaveLength(0)
    expect(sock().methods()).not.toContain(Methods.OperationsAcknowledge)
    expect(count()).toBe(0)
  })

  it('restores again on explicit refusal after an unknown event, not on a duplicate', async () => {
    const {store,tab,fail,sock,submitId,ui,count} = await routeSetup()
    const sent = store.send(tab.id,'original')
    const op = {operationId:submitId(),logicalId:'L',state:'unknown',seq:1}
    sock().event('session.operationChanged',op)
    expect(tab.draft).toBe('original')
    store.setDraft(tab.id,'edited after uncertainty')
    expect(tab.sending).toBe(true)
    expect(ui.ui.toasts).toHaveLength(1)
    await fail(Methods.SessionSubmit,'unavailable','not_accepted',undefined,true)
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('original')
    expect(ui.ui.toasts.at(-1)?.text).toMatch(/draft restored.*not accepted|草稿已恢复.*未被接受/)
    tab.draft = 'later'
    sock().event('session.operationChanged',{...op,state:'failed',seq:2,notDelivered:true})
    expect(tab.draft).toBe('later')
    expect(ui.ui.toasts).toHaveLength(2)
    expect(count()).toBe(1)
  })

  it('warns on a later unknown turn result, but not an ordinary acceptance or background replay', async () => {
    const {store,tab,reply,sock,submitId,ui,count} = await routeSetup()
    const sent = store.send(tab.id,'first')
    const op = {operationId:submitId(),logicalId:'L',state:'accepted',seq:1}
    await reply(Methods.SessionSubmit,op)
    expect(await sent).toBe(true)
    expect(ui.ui.toasts).toHaveLength(0)
    const unknown = {...op,reason:'terminal_unknown',seq:2}
    sock().event('session.operationChanged',unknown)
    expect(ui.ui.toasts).toHaveLength(1)
    const sync = store.resubscribe(tab)
    await reply(Methods.SessionSubscribe,snapshot('h',8,[],{logicalId:'L',activeRoute:'r',pendingOperations:[unknown]}))
    await sync
    sock().event('session.operationChanged',{...op,state:'acknowledged',seq:3})
    expect(ui.ui.toasts).toHaveLength(1)
    expect(tab.draft).toBe('')
    expect(count()).toBe(1)
  })

  it.each(['unknown','accepted','acknowledged'])('warns once for own %s despite event, reply and settlement races', async state => {
    const {store,tab,reply,count,sock,submitId,ui} = await routeSetup()
    const sent = store.send(tab.id,'possibly delivered')
    const op = {operationId:submitId(),logicalId:'L',state,reason:state==='accepted'?'terminal_unknown':undefined,seq:1}
    sock().event('session.operationChanged',op)
    expect(ui.ui.toasts).toHaveLength(1)
    expect(ui.ui.toasts[0].text).toMatch(state === 'accepted'
      ? /Turn outcome unknown · not retried|轮次结果未知 · 未重发/
      : /Delivery unknown · draft restored · not retried|送达情况未知 · 草稿已恢复 · 未重发/)
    expect(tab.draft).toBe(state === 'accepted' ? '' : 'possibly delivered')
    store.setDraft(tab.id, 'edited')
    await reply(Methods.SessionSubmit,op)
    expect(await sent).toBe(state === 'accepted')
    sock().event('session.operationChanged',op)
    const lookup = store.queryReceipt(tab,op.operationId)
    await reply(Methods.OperationsGet,{...op,state:'acknowledged',seq:2})
    await lookup
    expect(ui.ui.toasts).toHaveLength(1)
    expect(tab.draft).toBe('edited')
    expect((await import('@/stores/submissions')).submissionIds('L')).toEqual([])
    expect(tab.receipt).toBeUndefined()
    expect(store.pendingOperations(tab)).toEqual([])
    expect(sock().methods()).not.toContain(Methods.OperationsAcknowledge)
    expect(count()).toBe(1)
  })

  it('submits the displayed settings during refresh and restores a stale speed refusal without retry', async () => {
    const { store, tab, sock, pending, reply, fail, count } = await routeSetup({ activeThinking: 'high' })
    const { rememberSpeed } = await import('@/stores/routes')
    const { loadPreview } = await import('@/stores/modelPreviews')
    rememberSpeed(route, 'fast')
    const refresh = loadPreview(tab, true)
    const images = [{ mimeType: 'image/png', data: 'AQID' }]
    const sent = store.send(tab.id, 'look', { images })
    expect(pending(Methods.SessionSubmit)?.params).toMatchObject({
      session: 'h', text: 'look', routeId: 'r', thinking: 'high', speed: 'fast', images,
    })
    await reply(Methods.SessionModels, { ...preview, routes: [{ ...route, speeds: ['normal'] }] })
    await refresh
    await fail(Methods.SessionSubmit, 'unavailable', 'unsupported_speed', undefined, true)
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('look')
    expect(tab.receipt).toBeUndefined()
    expect((await import('@/stores/attachments')).editorImages[tab.id]).toMatchObject(images)
    expect(pending(Methods.OperationsGet)).toBeUndefined()
    expect(sock().methods().filter(m => m === Methods.SessionModels || m === Methods.ModelsPreview)).toEqual([Methods.SessionModels])
    expect(count()).toBe(1)
  })

  it.each(['not_accepted','cleanup_pending','binding_closing','settings_pending','unlocated_cwd','identity_pending','history_unavailable','binding_changed','model_catalog_timeout','history_checkpoint_unverified','not_primary_store','unverified_identity'])('returns body and RAM images on explicit admission refusal: %s',async reason => {
    const {tab,store,fail,count,pending} = await routeSetup()
    const images = [{mimeType:'image/png',data:'AAAA'}]
    const sent = store.send(tab.id,'my message',{images})
    tab.draft = 'new draft'
    await fail(Methods.SessionSubmit,'unavailable',reason, undefined, true)
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('my message')
    expect((await import('@/stores/attachments')).editorImages[tab.id]).toMatchObject(images)
    expect(pending(Methods.OperationsGet)).toBeUndefined()
    expect(count()).toBe(1)
  })

  it.each(['no such session','session closed'])('restores on a missing submit handle: %s',async message => {
    const {tab,store,fail,count,pending} = await routeSetup()
    const sent = store.send(tab.id,'not dispatched')
    await fail(Methods.SessionSubmit,'not_found','',message, true)
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('not dispatched')
    expect(pending(Methods.OperationsGet)).toBeUndefined()
    expect(count()).toBe(1)
  })

  it('restores on an opaque submit error, not again on a lookup miss', async () => {
    const {tab,store,fail,count,submitId,ui} = await routeSetup()
    const sent = store.send(tab.id,'ambiguous',{images:[{mimeType:'image/png',data:'AAAA'}]})
    const id = submitId()
    await fail(Methods.SessionSubmit,'not_found')
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('ambiguous')
    expect((await import('@/stores/attachments')).editorImages[tab.id]).toMatchObject([{mimeType:'image/png',data:'AAAA'}])
    store.setDraft(tab.id, 'edited')
    await fail(Methods.OperationsGet,'not_found')
    expect(tab.draft).toBe('edited')
    expect(ui.ui.toasts).toHaveLength(1)
    expect(tab.receipt).toBeUndefined()
    expect((await import('@/stores/submissions')).submissionIds('L')).toEqual([id])
    expect(count()).toBe(1)
  })

  describe('first send before submit', () => {
    const image = { id: 'one', name: 'first.png', size: 3, mimeType: 'image/png', data: 'AQID' }
    const key = storageKey('daemon', URL, 'views:v3')
    function expectNoReplay(sock: FakeSocket) {
      for (const method of [Methods.ModelsPreview, Methods.OperationsGet, Methods.SessionNew, Methods.SessionSubmit]) {
        expect(sock.methods()).not.toContain(method)
      }
    }
    async function start(text = 'first') {
      const env = await setup()
      const state = await import('@/features/composer/state')
      state.installComposerState()
      const tab = env.store.newDraft('/p')
      state.updateImages(tab, [image])
      const { submit } = await import('@/features/composer/actions')
      await declareModels(tab)
      const sent = submit(tab, text)
      expect(env.pending(Methods.ModelsPreview)).toBeUndefined()
      expect(env.pending(Methods.SessionNew)?.params).toEqual({ cwd: '/p', routeId: 'r', thinking: 'high' })
      return { ...env, state, tab, sent, submit }
    }

    it.each(['bad_request', 'unavailable', 'unknown'])('keeps RouteStatus empty during session.new and restores draft on %s for direct retry', async code => {
      const { store, pending, sock, fail, reply } = await setup({ defaultCwd: '/p' })
      const state = await import('@/features/composer/state')
      state.installComposerState()
      const { submit } = await import('@/features/composer/actions')
      const draft = store.newDraft('/p')
      store.setDraftWorktree(draft, '/tree')
      draft.draft = '  exact input\n'
      draft.staged.routeId = 'r'
      state.updateImages(draft, [image])
      await declareModels(draft)
      const status = await mountRouteStatus(draft)
      try {
        const sent = submit(draft, draft.draft)
        await flush()
        expect(status.text()).toBe('')
        expect(sock().methods()).not.toContain(Methods.WorktreesList)
        expect(pending(Methods.SessionNew)?.params).toEqual({ cwd: '/tree', projectCwd: '/p', routeId: 'r', thinking: 'high' })
        draft.draft = 'later'
        await fail(Methods.SessionNew, code)
        expect(await sent).toBe(false)
        await flush()
        expect(status.text()).toBe('')
        expect(store.newDraft('/p')).toBe(draft)
        expect(draft).toMatchObject({ cwd: '/tree', projectCwd: '/p', draft: '  exact input\n', staged: { routeId: 'r' }, sending: false, pending: '' })
        expect(draft.receipt).toBeUndefined()
        expect(state.attachmentsOf(draft.id)).toEqual([image])
        expect(store.setDraftWorktree(draft, '/p')).toBe(true)
        expect(sock().methods().filter(m => m === Methods.SessionNew || m === Methods.SessionSubmit || m === Methods.OperationsGet)).toEqual([Methods.SessionNew])
        // Direct retry succeeds on the same draft.
        await declareModels(draft)
        const retry = submit(draft, draft.draft)
        await reply(Methods.SessionNew, { session: { session: 'h', logicalId: 'L', cwd: '/p' } })
        await reply(Methods.SessionSubscribe, snapshot('h', 1, [], { ...routedMeta, cwd: '/p' }))
        await reply(Methods.SessionSubmit, { operationId: draft.receipt!.operationId, logicalId: 'L', state: 'completed' })
        expect(await retry).toBe(true)
      } finally { status.unmount() }
    })

    it('sends a worktree draft with its images, then starts clean at the project', async () => {
      const { store, pending, reply, sock } = await setup()
      const state = await import('@/features/composer/state')
      state.installComposerState()
      const { submit } = await import('@/features/composer/actions')
      const draft = store.newDraft()
      const project = draft.cwd
      state.updateImages(draft, [image])
      const key = state.attachmentKey(draft)
      store.setDraftWorktree(draft, '/tree')
      expect(state.attachmentKey(draft)).toBe(key)
      expect(store.hasWorkspaceDraft.value).toBe(true)
      expect(store.newDraft()).toBe(draft)
      expect(state.attachmentsOf(draft.id)).toEqual([image])
      draft.staged = { routeId: 'r', thinking: 'low' }
      const { rememberSpeed } = await import('@/stores/routes')
      rememberSpeed(route, 'fast')
      await declareModels(draft)
      const sent = submit(draft, 'first')
      expect(store.setDraftWorktree(draft, project)).toBe(false)
      expect(pending(Methods.ModelsPreview)).toBeUndefined()
      expect(await submit(draft, 'duplicate')).toBe(false)
      expect(sock().methods()).not.toContain(Methods.WorktreesList)
      expect(pending(Methods.SessionNew)?.params).toMatchObject({ cwd: '/tree', routeId: 'r', thinking: 'low' })
      // A later refresh or preference change must not retarget the first input.
      rememberSpeed(route, 'normal')
      await declareModels(draft, [{ ...route, routeId: 'other', images: false }])
      expect(store.setDraftWorktree(draft, project)).toBe(false)
      await reply(Methods.SessionNew, { session: { session: 'h', logicalId: 'L', cwd: '/tree' } })
      await reply(Methods.SessionSubscribe, snapshot('h', 1, [], { ...routedMeta, cwd: '/tree' }))
      expect(pending(Methods.SessionModels)).toBeUndefined()
      expect(pending(Methods.SessionSubmit)?.params).toMatchObject({
        text: 'first', routeId: 'r', thinking: 'low', speed: 'fast', images: [{ mimeType: image.mimeType, data: image.data }],
      })
      await reply(Methods.SessionSubmit, { operationId: draft.receipt!.operationId, logicalId: 'L', state: 'completed' })
      expect(await sent).toBe(true)
      const delivery = [Methods.SessionNew, Methods.SessionSubscribe, Methods.SessionSubmit]
      expect(sock().methods().filter(m => delivery.some(method => method === m))).toEqual(delivery)
      expect(draft.cwd).toBe('/tree')
      expect(draft).not.toHaveProperty('projectCwd')
      expect(store.setDraftWorktree(draft, project)).toBe(false)
      const next = store.newDraft()
      expect(next).toMatchObject({ cwd: project, draft: '', staged: {} })
      expect(next).not.toHaveProperty('projectCwd')
      expect(state.attachmentsOf(next.id)).toEqual([])
    })

    it('keeps input editable through a late catalog load without inventing a receipt', async () => {
      const env = await setup()
      const state = await import('@/features/composer/state')
      state.installComposerState()
      const { submit } = await import('@/features/composer/actions')
      const tab = env.store.newDraft('/p')
      state.updateImages(tab, [image])
      tab.draft = 'first'
      const loading = state.loadPreview(tab)
      expect(await submit(tab, tab.draft)).toBe(false)
      expect(tab).toMatchObject({ draft: 'first', sending: false, pending: '' })
      expect(tab.receipt).toBeUndefined()
      expect(state.attachmentsOf(tab.id)).toEqual([image])
      await env.reply(Methods.ModelsPreview, preview)
      await loading
      expect(env.sock().methods().filter(m => m === Methods.ModelsPreview)).toHaveLength(1)
      expect(env.pending(Methods.SessionModels)).toBeUndefined()
      expect(tab.receipt).toBeUndefined()
      expect(env.pending(Methods.SessionNew)).toBeUndefined()
      expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
      env.store.setDraft(tab.id, tab.draft + '\nlater edit')
      await declareModels(tab)
      const retry = env.store.send(tab.id, tab.draft)
      expect(env.pending(Methods.SessionNew)?.params).toMatchObject({ cwd: '/p', routeId: 'r' })
      await env.fail(Methods.SessionNew, 'bad_request')
      expect(await retry).toBe(false)
    })

    it('keeps the original checkout when the project changes before rejection and New opens afterwards', async () => {
      const env = await setup({ defaultCwd: '/p' })
      const state = await import('@/features/composer/state')
      const { submit } = await import('@/features/composer/actions')
      state.installComposerState()
      const original = env.store.newDraft('/p')
      env.store.setDraftWorktree(original, '/tree')
      state.updateImages(original, [image])
      await declareModels(original)
      const { setCwd } = await import('@/stores/workspace')
      const sent = submit(original, 'first')
      setCwd('/q')
      await flush()
      await env.fail(Methods.SessionNew, 'bad_request')
      expect(await sent).toBe(false)
      const next = env.store.newDraft()
      expect(next).toMatchObject({ cwd: '/q', draft: '' })
      expect(state.attachmentsOf(next.id)).toEqual([])
      expect(original).toMatchObject({ cwd: '/tree', projectCwd: '/p', draft: 'first' })
      expect(state.attachmentsOf(original.id)).toEqual([image])
      await declareModels(original)
      const retry = submit(original, original.draft)
      expect(env.pending(Methods.SessionNew)?.params).toMatchObject({ cwd: '/tree', projectCwd: '/p' })
      await env.fail(Methods.SessionNew, 'bad_request')
      expect(await retry).toBe(false)
    })

    it.each(['disconnect', 'switch'])('restores interrupted creation privately after a %s without sending its images elsewhere', async mode => {
      const env = await start()
      env.tab.draft = 'later'
      if (mode === 'disconnect') env.connection.disconnect()
      else {
        await startTestDaemon(env.connection, env.sock, {}, 'ws://127.0.0.1:8766/ws')
        expect(env.store.sessions.tabs).toEqual([env.store.sharedDraft.value])
        expect(env.store.sharedDraft.value).toMatchObject({ draft: '' })
      }
      expect(await env.sent).toBe(false)
      await startTestDaemon(env.connection, env.sock)
      await flush()
      expectNoReplay(env.sock())
      expect(localStorage.getItem(key)).not.toContain('first')
      const restored = env.store.activeTab.value
      const blank = env.store.newDraft('/p')
      await declareModels(blank)
      const sent = env.submit(blank, 'unrelated')
      await env.reply(Methods.SessionNew, { session: { session: 'h', logicalId: 'L', cwd: '/p' } })
      await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], { ...routedMeta, cwd: '/p' }))
      expect(env.pending(Methods.SessionSubmit)?.params).not.toHaveProperty('images')
      await env.reply(Methods.SessionSubmit, { operationId: blank.receipt!.operationId, logicalId: 'L', state: 'completed' })
      expect(await sent).toBe(true)
      expect(restored).toMatchObject({ cwd: '/p', draft: 'first\nlater', sending: false, staged: { routeId: 'r', thinking: 'high' } })
      expect(env.state.attachmentsOf(restored!.id)).toEqual([image])
    })

    it('restores a dropped creation in place without replay on automatic reconnect', async () => {
      const env = await start()
      env.sock().drop()
      expect(await env.sent).toBe(false)
      env.connection.retryNow()
      env.sock().open()
      env.sock().reply(env.sock().request(Methods.DaemonInfo)!.id!, info())
      await flush()
      expectNoReplay(env.sock())
      expect(env.store.activeTab.value).toBe(env.tab)
      const next = env.store.newDraft('/other')
      expect(next.draft).toBe('')
      expect(env.state.attachmentsOf(next.id)).toEqual([])
      expect(env.tab).toMatchObject({ cwd: '/p', draft: 'first' })
      expect(env.state.attachmentsOf(env.tab.id)).toEqual([image])
    })

    it('keeps a separate blank and the original images when newDraft is opened during session.new', async () => {
      const env = await start()
      const blank = env.store.newDraft('/p')
      await flush()
      expect(env.state.attachmentsOf(blank.id)).toEqual([])
      expect(env.state.attachmentsOf(env.tab.id)).toEqual([])
      await env.fail(Methods.SessionNew, 'bad_request')
      expect(await env.sent).toBe(false)
      expect(env.state.attachmentsOf(env.tab.id)).toEqual([image])
      expect(env.store.newDraft('/p')).toBe(blank)
      const { mount } = await import('@vue/test-utils')
      const sidebar = mount((await import('@/features/sidebar/Sidebar.vue')).default)
      try {
        await sidebar.get('[data-testid="recover-draft"]').trigger('click')
        expect(env.store.activeTab.value).toBe(env.tab)
        expect(env.tab.draft).toBe('first')
        await sidebar.get('[data-testid="discard-draft"]').trigger('click')
        const confirm = env.ui.ui.layers.at(-1)!
        expect(env.store.activeTab.value).toBe(env.tab)
        const discard = confirm.props.run as () => void
        discard()
        expect(env.store.getTab(env.tab.id)).toBeUndefined()
        expect(env.store.activeTab.value).toBe(blank)
        const { memoryImages } = await import('@/stores/attachments')
        expect(memoryImages.has(env.state.attachmentKey(env.tab))).toBe(false)
        expect(env.sock().methods().filter(method => method === Methods.SessionNew)).toHaveLength(1)
        expect(env.sock().methods()).not.toContain(Methods.SessionSubmit)
      } finally { sidebar.unmount() }
    })

    it('recovers images from an invalidated session without mixing them with New', async () => {
      const env = await setup({ defaultCwd: '/p' })
      const state = await import('@/features/composer/state')
      state.installComposerState()
      const blank = env.store.newDraft('/p')
      env.store.setDraftWorktree(blank, '/tree')
      const lost = env.store.openSession({ logicalId: 'gone', cwd: '/p' })!
      state.updateImages(lost, [image])
      await env.fail(Methods.SessionOpen, 'not_found')
      const [restored] = env.store.recoveredDrafts.value
      expect(restored).toMatchObject({ cwd: '/p' })
      expect(state.attachmentsOf(restored.id)).toEqual([image])
      expect(state.attachmentsOf(blank.id)).toEqual([])
      expect(env.sock().methods()).not.toContain(Methods.SessionNew)
    })

    it('keeps the first submit and its images on their bound session after a project change', async () => {
      const env = await start()
      await env.reply(Methods.SessionNew, { session: { session: 'h', logicalId: 'L', cwd: '/p' } })
      await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], { ...routedMeta, cwd: '/p' }))
      const operationId = env.tab.receipt!.operationId
      expect(env.pending(Methods.SessionSubmit)?.params).toMatchObject({ operationId, session: 'h', text: 'first' })
      const { setCwd } = await import('@/stores/workspace')
      setCwd('/next')
      await flush()
      const next = env.store.newDraft()
      next.draft = 'newer'
      const nextImage = { ...image, id: 'next', data: 'AgIC' }
      env.state.updateImages(next, [nextImage])
      await env.reply(Methods.SessionSubmit, { operationId, logicalId: 'L', state: 'completed' })
      expect(await env.sent).toBe(true)
      expect(env.store.activeTab.value).toBe(next)
      expect(next).toMatchObject({ cwd: '/next', draft: 'newer' })
      expect(env.state.attachmentsOf(next.id)).toEqual([nextImage])
      expect(env.tab).toMatchObject({ logicalId: 'L', session: 'h', cwd: '/p' })
      expect(env.sock().methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
    })

    it('isolates the first input when session.new releases the slot before a file exists', async () => {
      const env = await start()
      await env.reply(Methods.SessionNew, { session: { session: 'h', logicalId: 'L', cwd: '/p' } })
      const second = env.store.newDraft('/p')
      expect(env.state.attachmentsOf(second.id)).toEqual([])
      await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], { ...routedMeta, cwd: '/p' }))
      expect(env.pending(Methods.SessionSubmit)?.params).toMatchObject({ text: 'first', images: [{ data: image.data }] })
      await env.reply(Methods.SessionSubmit, { operationId: env.tab.receipt!.operationId, logicalId: 'L', state: 'completed' })
      expect(await env.sent).toBe(true)
    })

    it('claims a starting live row once when the draft receives its stable ID', async () => {
      const env = await start()
      const key = storageKey('daemon', URL, 'active')
      const info = { session: 'h', cwd: '/p', status: 'idle', phase: 'starting' }
      env.sock().event('sessions.live', { sessions: [info] })
      await flush()
      expect(env.store.sessions.tabs.filter(t => t.summary?.session === 'h')).toHaveLength(1)
      expect(localStorage.getItem(key)).toBeNull()
      await env.reply(Methods.SessionNew, { session: { ...info, logicalId: 'L', modified: 80 } })
      expect(env.store.sessions.tabs.filter(t => !env.store.isDraft(t))).toEqual([env.tab])
      expect(env.store.tabByLogicalId('L')).toBe(env.tab)
      expect(localStorage.getItem(key)).toBeNull()
      expect(env.sock().methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(1)
      env.store.closeSession(env.tab.id)
      await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], { logicalId: 'L' }))
      expect(await env.sent).toBe(false)
    })

    it('saves pending input on close during the first subscription and ignores its late reply', async () => {
      const env = await start()
      const target = { session: 'h', logicalId: 'L', cwd: '/p' }
      await env.reply(Methods.SessionNew, { session: target })
      expect(env.pending(Methods.SessionSubscribe)).toBeDefined()
      env.store.closeSession(env.tab.id)
      await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], { logicalId: 'L', activeRoute: 'r' }))
      expect(await env.sent).toBe(false)
      expect(env.sock().methods()).not.toContain(Methods.SessionSubmit)
      const reopened = env.store.openSession(target)!
      await flush()
      expect(reopened.draft).toBe('first')
      expect(env.state.attachmentsOf(reopened.id)).toEqual([image])
      env.connection.disconnect()
      expect(localStorage.getItem(key)).not.toContain(image.data)
      const page = await setup({}, true)
      expect(page.store.openSession(target)?.draft).toBe('first')
      expectNoReplay(page.sock())
    })
  })

  it('clears uncertainty when delivery is confirmed after a lookup miss', async () => {
    const {tab,store,fail,reply,submitId} = await routeSetup()
    const sent = store.send(tab.id,'original')
    const id = submitId()
    await fail(Methods.SessionSubmit,'not_found')
    await sent
    await fail(Methods.OperationsGet,'not_found')
    expect(tab.receipt).toBeUndefined()
    expect((await import('@/stores/submissions')).submissionIds('L')).toEqual([id])
    const lookup = store.queryReceipt(tab,id)
    await reply(Methods.OperationsGet,{operationId:id,logicalId:'L',state:'accepted'})
    await lookup
    expect(tab.operations?.get(id)?.state).toBe('accepted')
    expect(tab.draft).toBe('original')
    expect((await import('@/stores/submissions')).submissionIds('L')).toEqual([])
  })

  it.each([[false, 'low'], [true, 'low'], [false, undefined]] as const)('sends during an accepted turn immediately without speed (cached: %s, effort: %s)', async (cached, activeThinking) => {
    const { store, tab, sock, reply, pending, submitId } = await routeSetup({
      busy: true, activeThinking, thinking: 'high',
    }, { cached })
    const { rememberSpeed } = await import('@/stores/routes')
    rememberSpeed(route, 'fast')
    const sent = store.send(tab.id, 'redirect')
    expect(pending(Methods.SessionSubmit)?.params).toEqual({
      operationId: submitId(), session: 'h', text: 'redirect', routeId: 'r', ...(activeThinking ? { thinking: activeThinking } : {}),
    })
    expect(sock().methods()).not.toContain(Methods.SessionModels)
    expect(sock().methods()).not.toContain(Methods.ModelsPreview)
    await reply(Methods.SessionSubmit, { logicalId: 'L', operationId: submitId(), state: 'accepted' })
    expect(await sent).toBe(true)
  })

  it.each(['accepted','completed'])('settles lost reply by ID (%s), without editing a later identical draft',async state => {
    const {store,tab,reply,fail,count,submitId} = await routeSetup()
    const sent = store.send(tab.id,'original')
    const id = submitId()
    await fail(Methods.SessionSubmit,'unknown')
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('original')
    store.setDraft(tab.id,'')
    store.setDraft(tab.id,'original')
    const check = store.queryReceipt(tab,id)
    await reply(Methods.OperationsGet,{operationId:id,logicalId:'L',state})
    await check
    expect(tab.draft).toBe('original')
    expect((await import('@/stores/submissions')).submissionIds('L')).toEqual([])
    expect(count()).toBe(1)
  })

  it('bounds settled receipts across repeated submits while preserving pending operations', async () => {
    const active = {logicalId:'L',operationId:'running',state:'accepted'}
    const {tab,store,submitId,reply,sock} = await routeSetup({pendingOperations:[active]})
    let last = ''
    for (let i=0; i<384; i++) {
      const sent = store.send(tab.id,'next')
      const op = {logicalId:'L',operationId:submitId(),state:'accepted'}
      await reply(Methods.SessionSubmit,op)
      expect(await sent).toBe(true)
      if (i%2) sock().event('session.operationChanged',{...op,state:'completed'})
      sock().event('session.patch',{session:'h',revision:i+2,meta:{...tab.snapshot!.meta,pendingOperations:[active]}})
      last = op.operationId
    }
    expect(tab.operations!.size).toBeLessThanOrEqual(129)
    expect(tab.operations?.get(last)?.state).toBe('completed')
    expect(store.pendingOperations(tab)).toEqual([active])
  })

  it('keeps unknown input and high-water marks for outstanding RPCs under receipt pressure', async () => {
    const {store,tab,reply,sock,submitId,count} = await routeSetup()
    const sent = store.send(tab.id,'recover me')
    const unknown = {operationId:submitId(),logicalId:'L',state:'unknown',seq:2}
    await reply(Methods.SessionSubmit,unknown)
    expect(await sent).toBe(false)
    sock().event('session.patch',{session:'h',revision:2,meta:{...tab.snapshot!.meta,pendingOperations:[]}})
    const late = store.queryReceipt(tab,'late')
    const next = store.send(tab.id,'next')
    const id = submitId()
    const event = (operationId: string) => sock().event('session.operationChanged',{operationId,logicalId:'L',state:'completed',seq:3})
    event('late')
    event(id)
    for (let i=0; i<400; i++) event(`done-${i}`)
    await reply(Methods.OperationsGet,{operationId:'late',logicalId:'L',state:'accepted',seq:1})
    await late
    await reply(Methods.SessionSubmit,{operationId:id,logicalId:'L',state:'send_attempting',seq:1})
    expect(await next).toBe(true)
    expect(tab.operations!.size).toBeLessThanOrEqual(131)
    expect(tab.operations?.get('late')?.state).toBe('completed')
    expect(tab.operations?.get(id)?.state).toBe('completed')
    sock().event('session.operationChanged',{...unknown,state:'send_attempting',seq:1})
    expect(tab.operations?.get(unknown.operationId)).toEqual(unknown)
    expect(store.pendingOperations(tab)).toEqual([])
    const failed = {...unknown,notDelivered: true, state:'failed',seq:3,reason:'not_dispatched'}
    sock().event('session.operationChanged',failed)
    sock().event('session.operationChanged',failed)
    expect(tab.draft).toBe('recover me')
    expect(count()).toBe(2)
  })

  it('applies a late query for A without replacing B or restoring A as a draft',async () => {
    const {tab,store,submitId,reply} = await routeSetup()
    const first = store.send(tab.id,'one')
    const a = {operationId:submitId(),logicalId:'L',state:'accepted'}
    await reply(Methods.SessionSubmit,a)
    await first
    const checkA = store.queryReceipt(tab,a.operationId)
    const second = store.send(tab.id,'two')
    const b = {...a,operationId:submitId()}
    await reply(Methods.SessionSubmit,b)
    await second
    await reply(Methods.OperationsGet,{...a,state:'completed'})
    await checkA
    expect(tab.receipt?.operationId).toBe(b.operationId)
    expect(store.pendingOperations(tab).map(o=>o.operationId)).toEqual([b.operationId])
    expect(tab.draft).toBe('')
  })

  it('ignores an early lookup miss while the submit can still register',async () => {
    const {tab,store,submitId,reply,fail} = await routeSetup()
    const sent = store.send(tab.id,'in flight')
    const id = submitId()
    const check = store.queryReceipt(tab,id)
    await fail(Methods.OperationsGet,'not_found')
    await check
    await reply(Methods.SessionSubmit,{operationId:id,logicalId:'L',notDelivered: true, state:'failed',reason:'not_accepted'})
    await sent
    expect(tab.draft).toBe('in flight')
    expect(tab.receipt).toBeUndefined()
  })

  it.each([true,false])('does not regress a terminal event with late query and submit replies (seq: %s)',async seq => {
    const {store,tab,reply,sock,submitId} = await routeSetup()
    const sent = store.send(tab.id,'one')
    const op = {operationId:submitId(),logicalId:'L'}
    const check = store.queryReceipt(tab,op.operationId)
    sock().event('session.operationChanged',{...op,state:'completed',seq:seq?3:undefined})
    await reply(Methods.OperationsGet,{...op,state:'accepted',seq:seq?2:undefined})
    await reply(Methods.SessionSubmit,{...op,state:'send_attempting',seq:seq?1:undefined})
    await Promise.all([check,sent])
    expect(tab.receipt).toBeUndefined()
    expect(tab.operations?.get(op.operationId)?.state).toBe('completed')
    expect(tab.draft).toBe('')
  })

  it.each(['writer_closed','writer_unavailable'])('restores an unknown delivery once with attachments: %s', async reason => {
    const {store,tab,reply,submitId,count,sock,ui} = await routeSetup()
    const images = [{mimeType:'image/png',data:'AAAA'}]
    const sent = store.send(tab.id,'body',{images})
    const op = {operationId:submitId(),logicalId:'L',state:'unknown',reason,seq:1}
    await reply(Methods.SessionSubmit,op)
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('body')
    expect((await import('@/stores/attachments')).editorImages[tab.id]).toMatchObject(images)
    expect(ui.ui.toasts[0].text).toMatch(/Delivery unknown.*draft restored|送达情况未知.*草稿已恢复/)
    store.setDraft(tab.id, 'newer')
    sock().event('session.operationChanged',op)
    sock().event('session.operationChanged',{...op,state:'acknowledged',seq:2})
    expect(tab.draft).toBe('newer')
    expect(ui.ui.toasts).toHaveLength(1)
    expect(count()).toBe(1)
  })

  it('shows a definitive refusal reason only once even if the receipt arrives again', async () => {
    const {store,tab,fail,submitId,count,sock,ui} = await routeSetup()
    const sent = store.send(tab.id,'original')
    const operationId = submitId()
    await fail(Methods.SessionSubmit,'unavailable','new_refusal','unavailable',true)
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('original')
    expect(ui.ui.toasts[0].text).toContain('new_refusal')
    store.setDraft(tab.id,'edited')
    sock().event('session.operationChanged',{operationId,logicalId:'L',state:'failed',notDelivered:true,reason:'new_refusal'})
    expect(ui.ui.toasts).toHaveLength(1)
    expect(tab.draft).toBe('edited')
    expect(count()).toBe(1)
  })

  it('warns once when a restart restores our unsent input over a newer draft', async () => {
    const { store, tab, reply, submitId, sock, ui } = await routeSetup()
    const sent = store.send(tab.id, 'original')
    const op = { operationId: submitId(), logicalId: 'L' }
    await reply(Methods.SessionSubmit, { ...op, state: 'send_attempting' })
    await sent
    store.setDraft(tab.id, 'new edits')
    const receipt = { ...op, notDelivered: true, state: 'interrupted_unsent', reason: 'daemon_restarted' }
    const before = ui.ui.toasts.length
    sock().event('session.operationChanged', { ...receipt, operationId: 'other-client' })
    await flush()
    expect(tab.draft).toBe('new edits')
    expect(ui.ui.toasts).toHaveLength(before)
    sock().event('session.operationChanged', receipt)
    sock().event('session.operationChanged', receipt)
    await flush()
    expect(tab.draft).toBe('original')
    expect(ui.ui.toasts.slice(before)).toMatchObject([{
      level: 'warning', text: expect.stringMatching(/restart.*not sent.*draft restored|重启.*未发送.*已恢复草稿/i),
    }])
  })

  it.each([['new_reason', true], ['not_accepted', false]] as const)('distinguishes definitive and ambiguous submit errors: %s', async (reason, notDelivered) => {
    const {store, tab, fail, count, ui} = await routeSetup()
    const sent = store.send(tab.id, 'original')
    store.setDraft(tab.id, 'newer')
    await fail(Methods.SessionSubmit, 'unavailable', reason, undefined, notDelivered)
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('original')
    expect(ui.ui.toasts).toHaveLength(1)
    expect(ui.ui.toasts[0].text).toMatch(notDelivered ? /new_reason/ : /Delivery unknown|送达情况未知/)
    expect(count()).toBe(1)
  })

  it('uses delivery proof, not the reason name, when restoring input', async () => {
    const {store, tab, reply, submitId, count} = await routeSetup()
    for (const [reason, notDelivered] of [['new_reason', true], ['not_accepted', false]] as const) {
      const sent = store.send(tab.id, 'original')
      store.setDraft(tab.id, 'newer')
      await reply(Methods.SessionSubmit, {operationId:submitId(), logicalId:'L', state:'failed', reason, notDelivered})
      expect(await sent).toBe(false)
      expect(tab.draft).toBe(notDelivered ? 'original' : 'newer')
    }
    expect(count()).toBe(2)
  })

  it.each([
    ['interrupted_unsent', true], ['writer_unavailable', true], ['not_dispatched', true], ['dispatch_fenced', true],
    ['settings_unconfirmed', true], ['not_accepted', true], ['writer_closed', true], ['handoff_required', true],
    ['route_unavailable', true], ['unsupported_images', true], ['unsupported_speed', true], ['active_route_mismatch', true],
    ['writer_busy', true], ['turn_failed', false], ['interrupted', false], ['unrecognized', false],
  ] as const)('recovers only unsent RAM input when storage fails (%s)',async (outcome, unsent) => {
    const {store,tab,reply,submitId,sock,count} = await routeSetup()
    const disk = window.localStorage
    const spy = vi.spyOn(window,'localStorage','get').mockImplementation(()=>{throw new Error('private mode')})
    try {
      const images = [{mimeType:'image/png',data:'AAAA'}]
      const sent = store.send(tab.id,'body',{images})
      const op = {operationId:submitId(),logicalId:'L'}
      await reply(Methods.SessionSubmit,{...op,state:'send_attempting'})
      await sent
      const interrupted = outcome === 'interrupted_unsent'
      sock().event('session.operationChanged',{...op,notDelivered:unsent,state:interrupted?outcome:'failed',reason:interrupted?'':outcome})
      await flush()
      const { editorImages } = await import('@/stores/attachments')
      expect(spy).toHaveBeenCalled()
      expect(disk.getItem(storageKey('daemon',URL,'submissions'))).toBeNull()
      expect(editorImages[tab.id]).toMatchObject(unsent ? images : [])
      expect(tab.draft).toBe(unsent?'body':'')
      expect(count()).toBe(1)
      expect(tab.receipt).toBeUndefined()
    } finally {spy.mockRestore()}
  })

  const resized = {
    text: '[Image: original 2448x1848, displayed at 2000x1510. Multiply coordinates by 1.22 to map to original image.] [image1]',
    images: [{ data:'Yg==', mimeType:'image/png' }],
  }

  it.each([false, true])('keeps one first user echo through creation and delayed history (image=%s)', async withImage => {
    const {store, reply, pending, sock} = await setup()
    const tab = store.newDraft('/p')
    expect(store.isEmptyTab(tab)).toBe(true)
    await declareModels(tab)
    const images = withImage ? [{ data:'YQ==', mimeType:'image/png' }] : undefined
    const sent = store.send(tab.id, 'hello', { images })
    const check = () => {
      expect(store.isEmptyTab(tab)).toBe(false)
      expect(store.displayEchoes(tab)).toMatchObject([{ text: 'hello', images }])
    }
    check()
    expect(pending(Methods.SessionNew)).toBeDefined()
    await reply(Methods.SessionNew,{session:{session:'h',logicalId:'L'}})
    check()
    await reply(Methods.SessionSubscribe,snapshot('h',1,[],{logicalId:'L',activeRoute:'r'}))
    check()
    const operationId = (pending(Methods.SessionSubmit)!.params as {operationId:string}).operationId
    await reply(Methods.SessionSubmit,{operationId,logicalId:'L',state:'accepted',seq:5})
    await sent
    check()
    const item = { id:'u', role:'user', operationId, ...(withImage ? resized : { text:'hello' }) }
    sock().event('session.patch',{session:'h',revision:2,items:{start:0,items:[item]}})
    await flush()
    expect(tab.echoes.size).toBe(0)
    expect(tab.snapshot?.items).toHaveLength(1)
    expect(store.isEmptyTab(tab)).toBe(false)
  })

  it('shows the first prompt in a new session once across tool calls and a replay of its operation', async () => {
    const { store, reply, sock, pending } = await setup()
    const tab = store.newDraft('/p')
    await declareModels(tab)
    const text = '第一行\n第二行'
    const sent = store.send(tab.id, text)
    await reply(Methods.SessionNew, { session:{ session:'h', logicalId:'L' } })
    await reply(Methods.SessionSubscribe, snapshot('h', 1, [], { logicalId:'L', activeRoute:'r' }))
    const operationId = (pending(Methods.SessionSubmit)!.params as { operationId:string }).operationId
    await reply(Methods.SessionSubmit, { operationId, logicalId:'L', state:'accepted', seq:2 })
    expect(await sent).toBe(true)
    const { mount } = await import('@vue/test-utils')
    const { default: TranscriptView } = await import('@/features/transcript/TranscriptView.vue')
    const view = mount(TranscriptView, { props: { session: 'h', items: tab.snapshot!.items } })
    const bubble = '[data-testid="pending"]'
    expect(view.get(bubble).text()).toBe(text)

    const prompt = { id:'live', role:'user', operationId, text }
    const calls = [1, 2, 3].map(n => ({ id:`call${n}`, role:'tool', toolName:'codemode', hasResult:true }))
    sock().event('session.patch', { session:'h', revision:2, items:{ start:0, items:[prompt, ...calls] } })
    await flush()
    await view.setProps({ items: tab.snapshot!.items })
    expect(view.find(bubble).exists()).toBe(false)
    sock().event('session.patch', { session:'h', revision:3, items:{ start:4, items:[{ ...prompt, id:'replay' }] } })
    await flush()
    await view.setProps({ items: tab.snapshot!.items })
    expect(view.get('[data-testid="tool-group"]').attributes('data-count')).toBe('3')
    const rows = () => view.findAll('[data-history-block]').map(row => row.attributes('data-item-index'))
    expect(rows()).toEqual(['0', '1'])

    // The same text with a different or missing operation ID is independent.
    sock().event('session.patch', { session:'h', revision:4, items:{ start:5, items:[
      { ...prompt, id:'again', operationId:'another' }, { id:'anonymous', role:'user', text },
    ] } })
    await flush()
    await view.setProps({ items: tab.snapshot!.items })
    expect(rows()).toEqual(['0', '1', '5', '6'])
    expect(view.findAll('.bg-user').filter(row => row.text() === text)).toHaveLength(3)
    view.unmount()
  })

  describe('local echoes while sending in an existing session', () => {
    const history = [{id:'a',role:'assistant',text:'a'},{id:'u0',role:'user',text:'hello'},{id:'b',role:'assistant',text:'b'}]
    async function ready() {
      const env = await setup()
      const tab = env.store.openSession({session:'h',logicalId:'L',cwd:'/p'})!
      await env.reply(Methods.SessionSubscribe,{...snapshot('h',1,history,{logicalId:'L',activeRoute:'r'}),itemBase:10})
      await declareModels(tab)
      const user = (rev: number, operationId: string) => env.sock().event('session.patch',{session:'h',revision:rev,items:{start:13,items:[{id:'u1',role:'user',operationId,text:'hello',images:[{data:'x',mimeType:'image/png'}]}]}})
      return {...env, tab, user, submitId: () => (env.pending(Methods.SessionSubmit)?.params as {operationId:string}).operationId}
    }

    it.each([
      {text:'测试用的会话', count:1, native:'测试用的会话 [image1]'},
      {text:'', count:1, native:'[image1]'},
      {text:'first\nsecond', count:2, native:'first\nsecond [image1] [image2]'},
      {text:'see [image2] here', count:2, native:'see [image2] here [image1]'},
      {text:'see [image1]', count:1, native:'see [image1]'},
    ])('settles an image echo only on its native row: $native', async ({text, count, native}) => {
      const {store, tab, reply, sock, submitId} = await ready()
      const images = ['YQ==','Yg=='].slice(0,count).map(data => ({data, mimeType:'image/png'}))
      const sent = store.send(tab.id, text, {images})
      await flush()
      const operationId = submitId()
      await reply(Methods.SessionSubmit,{operationId,logicalId:'L',state:'accepted',seq:5})
      await sent
      const row = {id:'match',role:'user',text:native,images}
      const unrelated = [
        {...row,id:'no-id',text},
        {...row,id:'other-id',text,operationId:'other'},
        {...row,id:'assistant',role:'assistant',operationId},
        {...row,id:'extra',text:`${native} [image3]`},
        {...row,id:'different',text:`other ${native}`},
        {...row,id:'missing',images:images.slice(1)},
        {...row,id:'wrong',images:count === 2 ? [...images].reverse() : [{...images[0],data:'Yw=='}]},
      ]
      sock().event('session.patch',{session:'h',revision:2,items:{start:13,items:unrelated}})
      await flush()
      expect(store.displayEchoes(tab)).toMatchObject([{text,images}])
      sock().event('session.patch',{session:'h',revision:3,items:{start:13+unrelated.length,items:[{...row,operationId}]}})
      await flush()
      expect(tab.snapshot?.items.at(-1)).toMatchObject(row)
      expect(tab.echoes.size).toBe(0)
    })

    it('retires a resized screenshot even when earlier rows shrink', async () => {
      const { store, tab, reply, sock, submitId } = await ready()
      const sent = store.send(tab.id, '', { images:[{ data:'YQ==', mimeType:'image/png' }] })
      await flush()
      const operationId = submitId()
      await reply(Methods.SessionSubmit, { operationId, logicalId:'L', state:'accepted', seq:5 })
      await sent
      const row = { id:'shot', role:'user', operationId, ...resized }
      sock().event('session.patch', { session:'h', revision:2, items:{ start:11, items:[row] } })
      await flush()
      expect(tab.snapshot?.items.at(-1)).toMatchObject(row)
      expect(tab.echoes.size).toBe(0)
    })

    for (const nativeFirst of [false, true]) it(nativeFirst ? 'native item before ACK' : 'native item after ACK', async () => {
      const {store, tab, reply, sock, user, submitId} = await ready()
      const images = [{data:'x',mimeType:'image/png'}]
      const sent = store.send(tab.id, 'hello', {images})
      expect(store.displayEchoes(tab)).toMatchObject([{text:'hello', images, submitted:true}])
      await flush()
      const id = submitId()
      expect(store.displayEchoes(tab)).toMatchObject([{ operationId: id }])
      // A real older page with the same text, then a later patch, does not settle it.
      const { loadOlder } = await import('@/stores/sessionHistory')
      const page = loadOlder(tab)
      await reply(Methods.SessionHistory,{revision:1,itemBase:8,items:[{id:'u-old',role:'user',text:'hello'},{id:'x',role:'assistant',text:'x'}]})
      expect(await page).toBe(true)
      expect(tab.snapshot?.itemBase).toBe(8)
      sock().event('session.patch',{session:'h',revision:2,deltas:[{index:12,id:'b',text:'!'}]})
      await flush()
      expect(tab.snapshot?.items.at(-1)?.text).toBe('b!')
      expect(store.displayEchoes(tab)).toMatchObject([{ text: 'hello' }])
      if (nativeFirst) {
        user(3, id)
        await flush()
        expect(tab.echoes.size).toBe(0)
      }
      await reply(Methods.SessionSubmit,{operationId:id,logicalId:'L',state:'accepted',seq:5})
      await sent
      if (!nativeFirst) {
        expect(store.displayEchoes(tab)).toMatchObject([{ text: 'hello' }])
        user(3, id)
        await flush()
      }
      expect(tab.echoes.size).toBe(0)
      expect(tab.snapshot?.items.filter(it => it.role === 'user' && it.text === 'hello')).toHaveLength(3)
    })

    it('replaces a waiting echo on the next send and drops it once its operation leaves pending', async () => {
      const {store, tab, reply, sock, submitId} = await ready()
      const meta = (ops: unknown[], revision: number) => sock().event('session.patch',{session:'h',revision,meta:{...tab.snapshot!.meta,pendingOperations:ops}})
      const sent = store.send(tab.id, 'hello')
      await flush()
      const first = {operationId:submitId(),logicalId:'L',state:'accepted',seq:5}
      await reply(Methods.SessionSubmit,first)
      await sent
      meta([first], 2)
      await flush()
      expect(store.displayEchoes(tab)).toMatchObject([{operationId:first.operationId, text:'hello'}])
      const again = store.send(tab.id, 'again')
      expect(store.displayEchoes(tab)).toMatchObject([{text:'again', submitted:true}])
      await flush()
      const second = {operationId:submitId(),logicalId:'L',state:'accepted',seq:5}
      // A meta frame published while the submit is in flight does not clear it.
      meta([first], 3)
      await flush()
      expect(store.displayEchoes(tab)).toMatchObject([{ text: 'again' }])
      await reply(Methods.SessionSubmit,second)
      await again
      meta([second], 4)
      await flush()
      expect(store.displayEchoes(tab)).toMatchObject([{ operationId: second.operationId }])
      meta([], 5)
      await flush()
      expect(tab.echoes.size).toBe(0)
    })

    it('drops the echo when the input is not sent or unconfirmed', async () => {
      const {store, tab, reply, fail, submitId} = await ready()
      const sent = store.send(tab.id, 'hello')
      await flush()
      await fail(Methods.SessionSubmit,'unavailable','reconciliation_required', undefined, true)
      await sent
      expect(tab.echoes.size).toBe(0)
      const unknown = store.send(tab.id, 'again')
      await flush()
      expect(store.displayEchoes(tab)).toMatchObject([{ text: 'again' }])
      await reply(Methods.SessionSubmit,{operationId:submitId(),logicalId:'L',state:'unknown',seq:1})
      await unknown
      expect(tab.echoes.size).toBe(0)
    })

    const bubble = '[data-testid="pending"]'
    const images = [{ data: 'eA==', mimeType: 'image/png' }]
    async function transcript(busy: boolean) {
      const env = await ready()
      env.tab.snapshot!.meta.busy = busy
      const { mount } = await import('@vue/test-utils')
      const { default: TranscriptView } = await import('@/features/transcript/TranscriptView.vue')
      const view = mount(TranscriptView, { props: { session: 'h', items: env.tab.snapshot!.items } })
      return { ...env, view }
    }

    it.each([false, true])('dims the submitted text and images only while sending (busy=%s)', async busy => {
      const { store, tab, reply, sock, submitId, view } = await transcript(busy)
      const sent = store.send(tab.id, 'sending now', { images })
      await flush()
      const echo = view.get(bubble)
      expect(echo.get('.bg-user').text()).toBe('sending now')
      expect(echo.get('.bg-user').classes()).toContain('opacity-60')
      expect(echo.get('[data-testid="images"]').classes()).toContain('opacity-60')
      expect(echo.get('[role="status"]').text()).toMatch(/Sending…|正在发送…/)
      expect(tab.draft).toBe('')
      const accepted = { operationId: submitId(), logicalId:'L', state:'accepted', seq:2 }
      sock().event('session.operationChanged', accepted)
      await flush()
      expect(view.find(bubble + ' [role="status"]').exists()).toBe(false)
      expect(view.get(bubble).get('.bg-user').text()).toBe('sending now')
      expect(view.find(bubble + ' .opacity-60').exists()).toBe(false)
      await reply(Methods.SessionSubmit, accepted)
      await sent
      const item = { id:'new', role:'user', operationId:accepted.operationId, text:'sending now', images }
      sock().event('session.patch',{session:'h',revision:2,items:{start:13,items:[item]}})
      await flush()
      await view.setProps({ items: tab.snapshot!.items })
      expect(view.find(bubble).exists()).toBe(false)
      expect(view.text().match(/sending now/g)).toHaveLength(1)
      view.unmount()
    })

    it('keeps an image-only send dimmed through a provisional reply and unrelated history', async () => {
      const { store, tab, reply, sock, submitId, view } = await transcript(true)
      const sent = store.send(tab.id, '', { images })
      const op = { operationId: submitId(), logicalId: 'L', state: 'send_attempting', seq: 1 }
      await reply(Methods.SessionSubmit, op)
      await sent
      expect(view.get(bubble).get('[data-testid="images"]').classes()).toContain('opacity-60')
      expect(view.get(bubble).find('.bg-user').exists()).toBe(false)
      sock().event('session.patch',{session:'h',revision:2,items:{start:13,items:[{id:'other',role:'user',text:'earlier send'}]}})
      await flush()
      expect(view.get(bubble).get('[role="status"]').text()).toMatch(/Sending…|正在发送…/)
      sock().event('session.operationChanged', { ...op, state:'unknown', seq:2 })
      await flush()
      expect(view.find(bubble).exists()).toBe(false)
      expect((await import('@/stores/attachments')).editorImages[tab.id]).toMatchObject(images)
      expect(sock().methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
      view.unmount()
    })

    it('clears an idle completed command without a native item', async () => {
      const { store, tab, reply, submitId } = await ready()
      const sent = store.send(tab.id, '/help')
      await flush()
      await reply(Methods.SessionSubmit, { operationId:submitId(), logicalId:'L', state:'completed' })
      expect(await sent).toBe(true)
      expect(tab.echoes.size).toBe(0)
    })

    async function injecting() {
      const env = await transcript(true)
      const { store, tab, reply, sock, submitId, view } = env
      const run = { operationId:'run', logicalId:'L', state:'accepted', seq:1 }
      sock().event('session.patch', { session:'h', revision:2, meta:{ ...tab.snapshot!.meta, pendingOperations:[run] } })
      await flush()
      const complete = async (text: string) => {
        const sent = store.send(tab.id, text)
        const operationId = submitId()
        await reply(Methods.SessionSubmit, { operationId, logicalId:'L', state:'completed' })
        expect(await sent).toBe(true)
        return operationId
      }
      const bubbles = () => view.findAll(bubble).map(row => row.get('.bg-user').text())
      return { ...env, complete, bubbles }
    }

    it.each([true, false])('keeps a completed injection while sending another (accepted=%s)', async accepted => {
      const { store, tab, reply, submitId, view, complete, bubbles } = await injecting()
      await complete('first')
      expect(bubbles()).toEqual(['first'])
      const sent = store.send(tab.id, 'second')
      await flush()
      expect(bubbles()).toEqual(['first', 'second'])
      expect(view.findAll(bubble + ' .opacity-60').map(el => el.text())).toEqual(['second'])
      expect(view.findAll(bubble + ' [role="status"]')).toHaveLength(1)
      await reply(Methods.SessionSubmit, { operationId:submitId(), logicalId:'L',
        ...(accepted ? { state:'accepted' } : { state:'failed', reason:'not_accepted', notDelivered:true }) })
      expect(await sent).toBe(accepted)
      expect(bubbles()).toEqual(accepted ? ['first', 'second'] : ['first'])
      expect(view.find(bubble + ' .opacity-60').exists()).toBe(false)
      expect(view.find(bubble + ' [role="status"]').exists()).toBe(false)
      expect(tab.draft).toBe(accepted ? '' : 'second')
      await view.setProps({ readonly:true })
      expect(bubbles()).toEqual([])
      view.unmount()
    })

    it('retires identical injections once per native row across patches', async () => {
      const { tab, sock, view, complete, bubbles } = await injecting()
      const first = await complete('again')
      const second = await complete('again')
      expect(bubbles()).toEqual(['again', 'again'])
      const item = { id:'second', role:'user', operationId:second, text:' again ' }
      sock().event('session.patch', { session:'h', revision:3, items:{ start:13, items:[item] } })
      await flush()
      expect(bubbles()).toEqual(['again'])
      expect([...tab.echoes.keys()]).toEqual([first])
      sock().event('session.patch', { session:'h', revision:4, meta:tab.snapshot!.meta, items:{ start:13, items:[item] } })
      await flush()
      expect(bubbles()).toEqual(['again'])
      sock().event('session.patch', { session:'h', revision:5, items:{ start:14, items:[{ ...item, id:'first', operationId:first }] } })
      await flush()
      expect(bubbles()).toEqual([])
      view.unmount()
    })

    it('keeps an injection across a window jump until its row is loaded', async () => {
      const { tab, reply, sock, view, complete, bubbles } = await injecting()
      const { loadOlder } = await import('@/stores/sessionHistory')
      const operationId = await complete('target')
      sock().event('session.patch', { session:'h', revision:3, windowReset:true })
      await reply(Methods.SessionSubscribe, { ...tab.snapshot!, revision:3, itemBase:14, items:[] })
      expect(bubbles()).toEqual(['target'])
      const read = loadOlder(tab)
      await reply(Methods.SessionHistory, { revision:3, itemBase:13, items:[{ id:'new', role:'user', operationId, text:'target' }] })
      expect(await read).toBe(true)
      expect(bubbles()).toEqual([])
      view.unmount()
    })

    it('waits for the identified user row to hydrate, not just its placeholder', async () => {
      const { tab, reply, sock, view, complete, bubbles } = await injecting()
      const { loadDeferred } = await import('@/stores/sessionHistory')
      const operationId = await complete('target')
      const rows = ['other', 'target'].map(text => ({ id:text, role:'user', text, operationId:text === 'target' ? operationId : 'other' }))
      const stubs = rows.map(({ id, role, operationId }, i) => ({ id, role, operationId, deferredBytes:JSON.stringify(rows[i]).length }))
      sock().event('session.patch', { session:'h', revision:3, items:{ start:13, items:stubs } })
      await flush()
      expect(bubbles()).toEqual(['target'])
      for (const [index, row] of rows.entries()) {
        const json = JSON.stringify(row)
        const read = loadDeferred(tab, 13 + index)
        await reply(Methods.SessionItemChunk, { revision:3, data:btoa(json), next:json.length, done:true })
        expect(await read).toBe(true)
        await flush()
        expect(bubbles()).toEqual(index === 0 ? ['target'] : [])
      }
      view.unmount()
    })

    it.each(['native', 'stop', 'binding', 'run removal'])('bridges injection completion until %s', async end => {
      const { store, tab, reply, sock, submitId, view } = await transcript(true)
      const run = { operationId:'run', logicalId:'L', state:'accepted', seq:1 }
      let revision = 1
      const continuation = async (bindingEpoch = tab.snapshot!.meta.bindingEpoch) => {
        sock().event('session.patch', { session:'h', revision:++revision,
          meta:{ ...tab.snapshot!.meta, bindingEpoch, busy:true, pendingOperations:[run] } })
        await flush()
      }
      await continuation()
      const sent = store.send(tab.id, 'urgent', { images })
      await flush()
      const op = { operationId:submitId(), logicalId:'L' }
      const completed = { ...op, state:'completed', seq:3 }
      if (end === 'native') {
        await reply(Methods.SessionSubmit, { ...op, state:'accepted', seq:2 })
        await sent
        await continuation()
        expect(store.displayEchoes(tab)).toMatchObject([{ text:'urgent', images }])
        sock().event('session.operationChanged', completed)
      } else {
        await reply(Methods.SessionSubmit, completed)
        await sent
      }
      await continuation()
      expect(store.displayEchoes(tab)).toMatchObject([{ text:'urgent', images }])
      expect(view.get(bubble).get('.bg-user').text()).toBe('urgent')
      expect(view.get(bubble).get('[data-testid="images"]').classes()).not.toContain('opacity-60')
      expect(view.get(bubble).find('[role="status"]').exists()).toBe(false)
      if (end === 'native') {
        sock().event('session.patch', { session:'h', revision:++revision,
          items:{ start:13, items:[{ id:'new', role:'user', operationId:op.operationId, text:'urgent', images }] } })
      } else if (end === 'stop') {
        sock().event('session.operationChanged', { ...run, state:'failed', reason:'interrupted', seq:2 })
      } else if (end === 'binding') {
        await continuation(2)
      } else {
        sock().event('session.patch', { session:'h', revision:++revision,
          meta:{ ...tab.snapshot!.meta, busy:false, pendingOperations:[] } })
      }
      await flush()
      expect(view.find(bubble).exists()).toBe(false)
      view.unmount()
    })

    it.each([true, false])('keeps the new prompt when the earlier request ends first (event=%s)', async event => {
      const { store, tab, reply, sock, submitId, view } = await transcript(true)
      const run = { operationId:'run', logicalId:'L', state:'send_attempting', seq:1 }
      sock().event('session.patch', { session:'h', revision:2, meta:{ ...tab.snapshot!.meta, pendingOperations:[run] } })
      await flush()
      const sent = store.send(tab.id, 'still waiting')
      const own = { ...run, operationId:submitId() }
      await reply(Methods.SessionSubmit, own)
      await sent
      // Membership alone cannot confirm whether the new input reached the backend.
      sock().event('session.patch', { session:'h', revision:3, meta:tab.snapshot!.meta })
      await flush()
      expect(view.get(bubble).find('[role="status"]').exists()).toBe(true)
      if (event) sock().event('session.operationChanged', { ...run, state:'completed', seq:2 })
      sock().event('session.patch', { session:'h', revision:4, meta:{ ...tab.snapshot!.meta, pendingOperations:[own] } })
      await flush()
      expect(view.get(bubble).get('.bg-user').text()).toBe('still waiting')
      expect(view.get(bubble).get('[role="status"]').text()).toMatch(/Sending…|正在发送…/)
      sock().event('session.patch', { session:'h', revision:5,
        items:{ start:13, items:[{ id:'native', role:'user', operationId:own.operationId, text:'still waiting' }] } })
      await flush()
      expect(view.find(bubble).exists()).toBe(false)
      view.unmount()
    })

    it('removes a busy echo on rejection and restores the original draft and images', async () => {
      const {store, tab, reply, submitId} = await ready()
      tab.snapshot!.meta.busy = true
      const sent = store.send(tab.id, 'urgent', { images })
      await flush()
      expect(store.displayEchoes(tab)).toMatchObject([{ text:'urgent', images }])
      store.setDraft(tab.id, 'newer')
      await reply(Methods.SessionSubmit,{operationId:submitId(),logicalId:'L',state:'failed',reason:'not_accepted',notDelivered:true})
      expect(await sent).toBe(false)
      expect(tab.echoes.size).toBe(0)
      expect(tab.draft).toBe('urgent')
      expect((await import('@/stores/attachments')).editorImages[tab.id]).toMatchObject(images)
    })
  })

  it.each(['idle', 'working'])('restores the viewed %s Pi session and live work, leaving idle drafts and options for later', async status => {
    const first = await routeSetup({ file: '/p/a.jsonl' })
    const idle = first.store.openSession({ session: 'i', logicalId: 'idle', cwd: '/p' })!
    first.store.setDraft(idle.id, 'unsent')
    idle.staged = { routeId: 'later' }
    first.store.activate(first.tab.id)
    await vi.advanceTimersByTimeAsync(300)
    const key = storageKey('daemon', URL, 'views:v3')
    const saved = JSON.parse(localStorage.getItem(key)!)
    expect(saved.viewed).toBe('L')
    expect(saved.logicalTabs).toEqual([{ logicalId: 'L', cwd: first.tab.cwd, file: '/p/a.jsonl' }])
    // Previous versions saved all rows. None of these should force a background reopen.
    saved.logicalTabs.push(...['idle','gone','live'].map(logicalId => ({ logicalId, cwd: '/p' })))
    localStorage.setItem(key, JSON.stringify(saved))
    const { store, reply, pending, sock } = await setup({}, true, [
      { logicalId: 'idle', session: 'i', status: 'idle' },
      { logicalId: 'L', session: 'h', status },
      { logicalId: 'live', session: 'b', status: 'waiting' },
    ])
    expect(store.activeTab.value?.logicalId).toBe('L')
    expect(store.sessions.tabs.map(tab => tab.logicalId).sort()).toEqual(['L', 'live'])
    expect(store.tabByLogicalId('idle')).toBeUndefined()
    expect(pending(Methods.SessionOpen)?.params).toEqual({ logicalId: 'L' })
    await reply(Methods.SessionOpen, { session: { logicalId: 'L', session: 'h' } })
    expect(sock().sent.filter(f => f.method === Methods.SessionSubscribe).map(f => f.params)).toMatchObject([{session:'b'}, {session:'h'}])
    const restored = store.openSession({ logicalId: 'idle', session: 'i' })!
    expect(restored.draft).toBe('unsent')
    expect(restored.staged.routeId).toBe('later')
  })

  it('checks background receipts without reopening idle rows or replaying input', async () => {
    localStorage.clear()
    const receipt = { operationId: 'op', logicalId: 'pending', state: 'send_attempting' }
    localStorage.setItem(storageKey('daemon', URL, 'views:v3'), JSON.stringify({
      v: 3, drafts: { 'logical:pending': { draft: 'later', at: 1, receipt } },
      logicalTabs: ['pending', 'gone'].map(logicalId => ({ logicalId, cwd: '/p' })),
    }))
    const { store, reply, pending } = await setup({}, true)
    expect(pending(Methods.OperationsGet)?.params).toEqual({operationId: 'op'})
    await reply(Methods.OperationsGet, {...receipt, state: 'completed'})
    expect(store.sharedDraft.value).toMatchObject({ draft: '' })
    expect(store.tabByLogicalId('gone')).toBeUndefined()
    expect(store.tabByLogicalId('pending')?.draft).toBe('later')
    expect(pending(Methods.SessionOpen)).toBeUndefined()
    expect(pending(Methods.SessionSubmit)).toBeUndefined()
    expect(pending(Methods.SessionSubscribe)).toBeUndefined()
  })

  it.each([{state: 'unknown'}, {state: 'accepted', reason: 'terminal_unknown'}])('preserves a restored $state receipt on a background lookup miss', async status => {
    localStorage.clear()
    const receipt = { operationId: 'op', logicalId: 'L', ...status }
    localStorage.setItem(storageKey('daemon', URL, 'views:v3'), JSON.stringify({
      v: 3, drafts: { 'logical:L': { draft: 'later', at: 1, receipt } },
      logicalTabs: [{ logicalId: 'L', cwd: '/p' }],
    }))
    const { store, fail, ui } = await setup({}, true)
    await fail(Methods.OperationsGet, 'not_found')
    expect(store.tabByLogicalId('L')).toMatchObject({ receipt, draft: 'later' })
    expect(ui.ui.toasts).toHaveLength(0)
  })

  async function parkTitles(ids: string[], nativeName = '') {
    const env = await setup()
    for (const logicalId of ids) {
      env.store.openSession({ logicalId, session: logicalId, cwd: '/agent' })
      await env.reply(Methods.SessionSubscribe, snapshot(logicalId, 1, [], { logicalId, cwd: '/agent', nativeName, title: nativeName }))
    }
    env.store.newDraft()
    await flush()
    env.store.sweep(Date.now() + env.store.IDLE_KEEP_MS + 1)
    expect(env.store.sessions.tabs.filter(tab => !env.store.isDraft(tab)).map(tab => tab.phase)).toEqual(ids.map(() => 'parked'))
    return env
  }

  it('keeps the last live title across indexed lookups but accepts a later manual rename', async () => {
    const { store, reply, sock } = await parkTitles(['one'], 'Latest')
    const tab = store.tabByLogicalId('one')!
    expect(store.tabTitle(tab)).toBe('Latest')
    await vi.advanceTimersByTimeAsync(160)
    const row = { logicalId: 'one', indexName: '', nativeName: 'Old', title: 'Old' }
    await reply(Methods.SessionsList, { sessions: [row] })
    expect(store.tabTitle(tab)).toBe('Latest')
    sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(160)
    await reply(Methods.SessionsList, { sessions: [{ ...row, indexName: 'Alias', title: 'Alias' }] })
    expect(store.tabTitle(tab)).toBe('Alias')
  })

  it('prunes vanished parked rows but preserves their drafts, untitled rows and unresolved operations', async () => {
    const { store, reply } = await parkTitles(['gone','untitled','pending'])
    store.tabByLogicalId('gone')!.draft = 'unsent'
    store.tabByLogicalId('pending')!.receipt = { operationId: 'op', logicalId: 'pending', state: 'send_attempting' }
    await vi.advanceTimersByTimeAsync(160)
    await reply(Methods.SessionsList, { sessions: [{ logicalId: 'untitled' }] })
    expect(store.sessions.tabs.filter(t => !store.isDraft(t)).map(t => t.logicalId).sort()).toEqual(['pending','untitled'])
    await vi.advanceTimersByTimeAsync(260)
    const saved = JSON.parse(localStorage.getItem(storageKey('daemon', URL, 'views:v3'))!)
    expect(saved.drafts['logical:gone'].draft).toBe('unsent')
    expect(saved.drafts['logical:pending'].receipt.operationId).toBe('op')
  })

  it('does not prune parked tabs from failed, unfiltered or paginated history lookups', async () => {
    const { store, reply, fail, sock } = await parkTitles(['a'])
    await vi.advanceTimersByTimeAsync(160)
    await fail(Methods.SessionsList, 'backend')
    for (const result of [{ sessions: [{ logicalId: 'other' }] }, { sessions: [], next: 'more' }]) {
      sock().event('sessions.changed', {})
      await vi.advanceTimersByTimeAsync(160)
      await reply(Methods.SessionsList, result)
      expect(store.tabByLogicalId('a')?.phase).toBe('parked')
    }
    sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(160)
    store.activate(store.tabByLogicalId('a')!.id)
    await reply(Methods.SessionsList, { sessions: [] })
    expect(store.activeTab.value?.logicalId).toBe('a')
  })

  it('does not append lost session input to an unrelated worktree draft', async () => {
    const { store, fail } = await setup({ defaultCwd: '/p' })
    const wt = store.newDraft('/p')
    store.setDraftWorktree(wt, '/tree')
    wt.draft = 'feature'
    const gone = store.openSession({ logicalId: 'gone', cwd: '/p' })!
    gone.draft = 'main only'
    await fail(Methods.SessionOpen, 'not_found')
    expect(store.newDraft('/p')).toMatchObject({ draft: 'feature', cwd: '/tree' })
    expect(store.sessions.tabs.find(t => t.draft === 'main only')).toMatchObject({ cwd: '/p', isolated: true })
  })

  it('retires a deleted logical session when reopening the viewed tab and recovers its text', async () => {
    localStorage.clear()
    localStorage.setItem(storageKey('daemon', URL, 'views:v3'), JSON.stringify({
      v: 3, drafts: { 'logical:gone': { draft: 'unsent', at: 1 } },
      viewed: 'gone', logicalTabs: [{ logicalId: 'gone', cwd: '/p' }],
    }))
    const { store, fail } = await setup({}, true)
    await fail(Methods.SessionOpen, 'not_found')
    expect(store.sessions.tabs.every(t => store.isDraft(t))).toBe(true)
    expect(store.isDraft(store.activeTab.value)).toBe(true)
    expect(store.activeTab.value?.draft).toBe('unsent')
  })

  it('stops loading when reopening is refused while connected, and Retry sync opens it again', async () => {
    localStorage.clear()
    localStorage.setItem(storageKey('daemon', URL, 'views:v3'), JSON.stringify({
      v: 3, drafts: { 'logical:kept': { draft: 'unsent', at: 1 } },
      viewed: 'kept', logicalTabs: [{ logicalId: 'kept', cwd: '/p' }],
    }))
    const { store, fail, pending, reply } = await setup({}, true)
    await fail(Methods.SessionOpen, 'unavailable')
    const tab = store.activeTab.value!
    expect([tab.logicalId, tab.phase, tab.session, tab.draft]).toEqual(['kept', 'sync-failed', '', 'unsent'])
    // An online timeout is treated the same; no automatic retry.
    void store.resubscribe(tab)
    await flush()
    await fail(Methods.SessionOpen, 'unknown')
    expect(tab.phase).toBe('sync-failed')
    expect(pending(Methods.SessionOpen)).toBeUndefined()
    void store.resubscribe(tab)
    await flush()
    expect((await reply(Methods.SessionOpen, { session: { session: 'h', logicalId: 'kept' } })).params).toEqual({ logicalId: 'kept' })
    expect(pending(Methods.SessionSubscribe)).toBeDefined()
  })

  it('looks up parked titles from another project without reopening or mixing sessions', async () => {
    const { store, pending, reply } = await parkTitles(['a','b'])
    await vi.advanceTimersByTimeAsync(160)
    expect(pending(Methods.SessionsList)?.params).toEqual({ logicalIds: ['a','b'], indexed: true })
    await reply(Methods.SessionsList, { sessions: [
      { logicalId: 'b', indexName: '', nativeName: '', title: 'Second task', firstMessage: 'Second task' },
      { logicalId: 'a', indexName: 'First task', nativeName: '', title: 'First task' },
      { logicalId: 'unrelated', indexName: 'Do not use this', nativeName: '', title: 'Do not use this' },
    ] })
    expect(store.tabTitle(store.tabByLogicalId('a')!)).toBe('First task')
    expect(store.tabTitle(store.tabByLogicalId('b')!)).toBe('Second task')
    expect(pending(Methods.SessionOpen)).toBeUndefined()
    expect(pending(Methods.SessionSubscribe)).toBeUndefined()
  })

  it('requires manual retry with the new binding’s catalog, even for an active route', async () => {
    const { store, tab, sock, pending, reply, count, submitId } = await routeSetup({ bindingEpoch: 1 })
    sock().event('session.patch', { session: 'h', revision: 2, meta: { ...tab.snapshot!.meta, bindingEpoch: 2 } })
    expect(tab.snapshot?.meta).toMatchObject({ bindingEpoch: 2, activeRoute: 'r' })
    expect(await store.send(tab.id, 'keep')).toBe(false)
    expect(tab).toMatchObject({ draft: 'keep', pending: '', sending: false })
    expect(tab.receipt).toBeUndefined()
    expect(sock().methods()).not.toContain(Methods.SessionModels)
    expect(sock().methods()).not.toContain(Methods.ModelsPreview)
    expect(sock().methods()).not.toContain(Methods.SessionNew)
    store.setDraft(tab.id, 'edited')
    await declareModels(tab)
    await flush()
    expect(count()).toBe(0)
    const sent = store.send(tab.id, tab.draft)
    expect(pending(Methods.SessionSubmit)?.params).toMatchObject({ text: 'edited', routeId: 'r' })
    await reply(Methods.SessionSubmit, { logicalId: 'L', operationId: submitId(), state: 'accepted' })
    expect(await sent).toBe(true)
    expect(count()).toBe(1)
  })

  it('shows the imported model before preview and binds only its exact route on send', async () => {
    const { tab, store, pending, reply, submitId } = await routeSetup({
      source:'cx', phase:'cold', activeRoute:undefined, model:{ provider:'codex', id:'native' }, thinking:'high',
    }, { cached: false })
    const { mount } = await import('@vue/test-utils')
    const { default: Controls } = await import('@/features/composer/ModelControls.vue')
    const w = mount(Controls, { props:{tab} })
    try {
      expect(w.get('[data-testid="model-name"]').text()).toBe('native')
      // The backend is named only once the catalog lists several.
      expect(w.find('[data-testid="model-backend"]').exists()).toBe(false)
      const model = { ...route, backendName:'Original', model:'native', name:'native', thinking:['high'], routeId:'match' }
      const { rememberSpeed } = await import('@/stores/routes')
      rememberSpeed(model, 'fast')
      const routes = [{ ...model, backendId:'other', backendName:'Other', routeId:'wrong' }, model]
      ;(await import('@/stores/prefs')).savePref('lastRoute', 'wrong', 'daemon')
      await reply(Methods.SessionModels, { ...preview, current: { provider: 'codex', id: 'native' }, routes })
      expect(w.get('[data-testid="model-name"]').text()).toBe('native')
      expect(w.get('[data-testid="model-backend"]').text()).toBe('Original')
      expect(w.get('[data-testid="model-button"]').attributes('title')).toContain('Original · native')
      const images = [{ mimeType: 'image/png', data: 'AQID' }]
      const sending = store.send(tab.id, 'continue', { images })
      expect(pending(Methods.SessionModels)).toBeUndefined()
      expect(pending(Methods.ModelsPreview)).toBeUndefined()
      expect(pending(Methods.SessionSubmit)?.params).toMatchObject({ routeId:'match', thinking:'high', speed:'fast', images })
      await reply(Methods.SessionSubmit, { operationId:submitId(),logicalId:'L',state:'accepted' })
      expect(await sending).toBe(true)
    } finally { w.unmount() }
  })

  it('never substitutes another instance for a missing historical route', async () => {
    const {tab,store,pending} = await routeSetup({
      source:'cx', phase:'cold', activeRoute:undefined, model:{ provider:'codex', id:'same' }, thinking:'high',
    }, { cached: false })
    await declareModels(tab, [{ ...route, backendId:'other', model:'same', thinking:['high'], routeId:'wrong' }])
    const sending = store.send(tab.id,'keep this')
    expect(pending(Methods.SessionModels)).toBeUndefined()
    expect(await sending).toBe(false)
    expect(tab.draft).toBe('keep this')
    expect(tab.receipt).toBeUndefined()
    expect(pending(Methods.SessionSubmit)).toBeUndefined()
  })

  it('uses the live title while a logical session is opening instead of exposing its ID', async () => {
    const {store} = await setup({},false,[{logicalId:'opaque',session:'h',status:'working',title:'A real title',file:'',cwd:'/p'}])
    const {summaryTitle} = await import('@/features/sidebar/history')
    const tab = store.tabByLogicalId('opaque')!
    expect(store.tabTitle(tab)).toBe('A real title')
    expect(summaryTitle({logicalId:'opaque',file:'',nativeId:'native',indexName:'',nativeName:'',title:'',cwd:'/p',modified:0})).not.toMatch(/opaque|native/)
  })

  it('keeps a first-turn approval visible before any transcript item', async () => {
    const { tab, store } = await routeSetup({ dialogs: [{ id: 'approval', method: 'confirm', created: 1 }] })
    expect(tab.pending).toBe('')
    expect(tab.snapshot?.items).toEqual([])
    expect(store.isEmptyTab(tab)).toBe(false)
  })

  it.each([
    {},
    { file: '/pi' },
    { file: '/pi', bindingEpoch: 2, thinking: 'medium' },
    { file: '/pi', activeThinking: 'high' },
    { file: '/pi', activeRoute: '' },
    { file: '/pi', pendingOperations: [{ logicalId: 'L', operationId: 'active', state: 'accepted' }] },
  ] as const)('submits directly when busy regardless of the snapshot %j', async (fields) => {
    const {tab,reply,submitId,pending} = await routeSetup({busy:true,...JSON.parse(JSON.stringify(fields))})
    const {submit} = await import('@/features/composer/actions')
    if (!tab.snapshot?.meta.activeRoute) tab.staged = { routeId: 'r' }
    const sent = submit(tab,'input')
    expect(pending(Methods.SessionSubmit)?.params).toMatchObject({ text: 'input', session: 'h' })
    expect(pending(Methods.SessionSubmit)?.params).not.toHaveProperty('intent')
    await reply(Methods.SessionSubmit,{operationId:submitId(),logicalId:'L',state:'accepted'})
    await sent
  })
})
