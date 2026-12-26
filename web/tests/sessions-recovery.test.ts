import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Methods } from '@/protocol/types'
import { storageKey } from '@/lib/storage'
import { type FakeSocket, bootTestPage, flush, snapshot, startTestDaemon } from './helpers'
import { URL, declareModels, mountRouteStatus, preview, route, routedMeta, routeSetup, setup } from './sessions-helpers'

// Page stores share a daemon URL. Discard their debounced writes between tests,
// but keep the same clock across every page (including reloads) in one test.
beforeEach(() => vi.useFakeTimers())
afterEach(() => vi.useRealTimers())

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
    const stop = watch(() => [tab.sending, tab.pending, tab.firstEcho, tab.draft], changed, { flush: 'sync' })
    const sent = env.store.send(tab.id,'private draft')
    stop()
    expect(changed).not.toHaveBeenCalled()
    expect(tab.creationId).toBeUndefined()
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
    expect(pending(Methods.SessionSubmit)?.params).toMatchObject({ routeId: 'r', intent: 'next', speed: 'fast' })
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
    const row = {name:'\u001b[32mCold\u001b[0m\u202eCodex\u0085test',logicalId:'logical-\u202eopaque',file:'',cwd:'/p'}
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
      await reply(Methods.SessionsList,{sessions:[{...row,logicalId:'other',name:'unrelated'}]})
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
    ['unsupported_images', [/accepts images|支持图片/]],
    ['handoff_required', [/\/handoff/]],
  ] as const)('explains the submit refusal %s without retrying', async (reason, messages) => {
    const { store, tab, ui, reply, submitId, count } = await routeSetup()
    const sent = store.send(tab.id, 'continue')
    await reply(Methods.SessionSubmit, { operationId: submitId(), logicalId: 'L', state: 'failed', reason })
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('continue')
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

  it('does not seed hidden live rows into ordinary Active or Recents',async () => {
    const row = {session:'h',logicalId:'hidden-L',file:'',cwd:'/p',hidden:true}
    const {store} = await setup({},false,[row])
    expect(store.activeTabs.value).toEqual([])
    const {threadRows,unsavedLive} = await import('@/features/sidebar/history')
    const {daemon} = await import('@/stores/daemon')
    expect(unsavedLive(daemon.live,'/p')).toEqual([])
    expect(threadRows(daemon.live,daemon.live)).toEqual([])
    expect(threadRows(daemon.live,daemon.live,true)[0].summary.logicalId).toBe('hidden-L')
  })

  it.each([false, true])('announces a queued reply only when the tab was busy (busy=%s)', async (busy) => {
    const { tab, store, ui, reply, submitId, sock, pending } = await routeSetup({ busy })
    const sending = store.send(tab.id, 'hello')
    const op = { logicalId: 'L', operationId: submitId(), state: 'queued', seq: 2 }
    sock().event('session.operationChanged', op) // may clear the first echo before the reply
    await reply(Methods.SessionSubmit, op)
    expect(await sending).toBe(true)
    expect(tab.operations?.get(op.operationId)?.state).toBe('queued')
    expect(pending(Methods.OperationsGet)).toBeTruthy()
    expect(ui.ui.toasts.some(t => /Queued for the next turn|已排入下轮队列/.test(t.text))).toBe(busy)
  })

  it('shows queued Codex input in the transcript and retires each bubble by operation ID', async () => {
    const { tab, store, reply, submitId, sock, count } = await routeSetup({ busy: true, source: route.backendId })
    const { mount } = await import('@vue/test-utils')
    const { default: Transcript } = await import('@/features/transcript/TranscriptView.vue')
    const w = mount(Transcript, { props: { session: tab.session, items: [] } })
    const bubbles = () => w.findAll('[data-testid="queued-message"]').map(b => b.text())
    const queue = async (withImage: boolean) => {
      const images = withImage ? [{ mimeType: 'image/png', data: 'AAAA' }] : undefined
      const sending = store.send(tab.id, 'same text', { images })
      const op = { logicalId: 'L', operationId: submitId(), state: 'queued', seq: 2 }
      sock().event('session.operationChanged', op)
      await reply(Methods.SessionSubmit, op)
      expect(await sending).toBe(true)
      return op
    }
    try {
      const first = await queue(true)
      const second = await queue(false)
      expect(store.isEmptyTab(tab)).toBe(false)
      expect(bubbles()).toEqual(['same text', 'same text'])
      expect(w.find('[data-testid="image-thumb"]').exists()).toBe(true)
      sock().event('session.operationChanged', { ...first, state: 'accepted', seq: 5 })
      await reply(Methods.OperationsGet, first) // stale queued reply
      await w.setProps({ items: [{ role: 'user', id: 'u', text: 'same text' }] })
      expect(w.findAll('[data-role="user"]')).toHaveLength(1)
      expect(bubbles()).toEqual(['same text'])
      expect(w.find('[data-testid="image-thumb"]').exists()).toBe(false)
      sock().event('session.operationChanged', { ...second, state: 'cancelled', seq: 7 })
      await flush()
      expect(bubbles()).toEqual([])
      expect(tab.draft).toBe('same text')
      expect(count()).toBe(2)
    } finally { w.unmount() }
  })

  it('reads queued text after reload only for the matching session and pending IDs', async () => {
    localStorage.clear()
    localStorage.setItem(storageKey('daemon', URL, 'queued-input'), JSON.stringify({
      mine: { logicalId: 'L', text: 'saved message' },
      other: { logicalId: 'other', text: 'wrong session' },
      old: { logicalId: 'L', text: 'stale message' },
    }))
    const pendingOperations = ['mine', 'other'].map(operationId => ({ logicalId: 'L', operationId, state: 'queued' }))
    const queuedPreviews = { mine: { text: 'short…' }, other: { text: 'from TUI', imageCount: 1 } }
    const { tab, reply } = await routeSetup({ pendingOperations, queuedPreviews, queuePaused: true }, { keepStorage: true })
    const { mount } = await import('@vue/test-utils')
    const { default: Queued } = await import('@/features/transcript/QueuedMessages.vue')
    const w = mount(Queued, { props: { tab } })
    try {
      expect(w.findAll('[data-testid="queued-message"]')).toHaveLength(2)
      expect(w.text()).toContain('saved message')
      expect(w.text()).toContain('from TUI')
      expect(w.text()).toMatch(/1 image|1 张图片/)
      expect(w.text()).not.toMatch(/wrong session|stale message|short…/)
      await w.findAll('[data-testid="queue-cancel"]')[1].trigger('click')
      expect((await reply(Methods.SessionCancelPending, {})).params).toEqual({session:'h',operationId:'other'})
      await w.get('[data-testid="queue-resume"]').trigger('click')
      expect((await reply(Methods.SessionResumePending, {})).params).toEqual({session:'h'})
    } finally { w.unmount() }
  })

  it('keeps routine receipts out of the composer without losing stop or cancel state',async () => {
    const ops = ['accepted','send_attempting','registered','queued'].map(state => ({logicalId:'L',operationId:'id-'+state,state}))
    const {tab,store} = await routeSetup({busy:true,switchState:'waiting',pendingOperations:ops})
    const w = await mountRouteStatus(tab)
    try {
      expect(w.text()).not.toMatch(/id-|Check receipt|查询回执|Pending|待结算/)
      expect(w.text()).toBe('')
      expect(store.pendingOperations(tab)).toHaveLength(4)
    } finally {w.unmount()}
  })

  it.each(['preparing','dispatching','blocked',undefined])('hides switch progress and queries the clicked pending ID (%s)',async switchState => {
    const a = {logicalId:'L',operationId:'A',state:'unknown'}
    const b = {...a,operationId:'B'}
    const {tab,pending,reply} = await routeSetup({switchState,pendingOperations:[a,b]})
    const w = await mountRouteStatus(tab)
    try {
      expect(w.text()).not.toMatch(/Route switch|路由切换/)
      const buttons = w.findAll('button').filter(b=>/Check receipt|查询回执/.test(b.text()))
      await buttons[1].trigger('click')
      expect(pending(Methods.OperationsGet)?.params).toEqual({operationId:'B'})
      await reply(Methods.OperationsGet,{...b,state:'completed'})
      expect(w.text()).not.toMatch(/ · B/)
      expect(w.text()).toMatch(/ · A/)
    } finally {w.unmount()}
  })

  it('explains unsupported image input and keeps the draft without retrying', async () => {
    const { tab, store, fail, count, ui } = await routeSetup()
    const sent = store.send(tab.id, 'look', { images: [{ mimeType: 'image/png', data: 'eA==' }] })
    await fail(Methods.SessionSubmit, 'unavailable', 'unsupported_images')
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('look')
    expect(ui.ui.toasts.at(-1)?.text).toMatch(/accepts images|支持图片/)
    expect(count()).toBe(1)
  })

  it('restores a pre-registration rejection and permits another explicit submit',async () => {
    const {tab,store,fail,reply,submitId,count,ui} = await routeSetup()
    const first = store.send(tab.id,'fresh')
    const old = submitId()
    await fail(Methods.SessionSubmit,'unavailable','reconciliation_required')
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
    const {store,tab,reply,fail,submitId,pending,sock} = await routeSetup()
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
    expect(sock().sent.filter(f=>f.method===Methods.SessionSubmit).map(f=>(f.params as {text:string}).text)).toEqual(['old body','new body'])
    expect(tab.draft).toBe('')
  })

  it.each(['timeout','unknown'])('offers a read-only receipt check for an own submit with no reply or event (%s)', async outcome => {
    const {tab,store,reply,fail,submitId,pending,count,sock} = await routeSetup()
    const w = await mountRouteStatus(tab)
    const checks = () => w.findAll('button').filter(b=>/Check receipt|查询回执/.test(b.text()))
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
      expect(w.text()).toContain(id)
      expect(w.text()).not.toMatch(/Acknowledge|确认知悉|Retrieve input|取回输入/)
      expect(checks()).toHaveLength(1)
      // Another session's receipt is never shown here.
      const own = tab.receipt!
      tab.receipt = {...own,logicalId:'OTHER'}
      await flush()
      expect(checks()).toHaveLength(0)
      tab.receipt = own
      await flush()
      await checks()[0].trigger('click')
      expect(pending(Methods.OperationsGet)?.params).toEqual({operationId:id})
      await reply(Methods.OperationsGet,{operationId:id,logicalId:'L',state:'completed',seq:3})
      await flush()
      expect(w.text()).toBe('')
      expect(tab.receipt).toBeUndefined()
      expect(count()).toBe(1)
      expect(sock().methods()).not.toContain(Methods.OperationsAcknowledge)
    } finally { w.unmount() }
  })

  it('hands a missing local receipt to the existing recovery row and drops it on an authoritative snapshot', async () => {
    const {tab,store,reply,fail,submitId,count} = await routeSetup()
    const w = await mountRouteStatus(tab)
    try {
      const first = store.send(tab.id,'lost')
      const a = submitId()
      await fail(Methods.SessionSubmit,'unknown')
      await first
      await w.findAll('button').find(b=>/Check receipt|查询回执/.test(b.text()))!.trigger('click')
      await fail(Methods.OperationsGet,'not_found')
      await flush()
      expect(tab.missingReceipts?.has(a)).toBe(true)
      expect(w.findAll('button').filter(b=>/Check receipt|查询回执/.test(b.text()))).toHaveLength(1)
      expect(w.text()).toMatch(/Retrieve input|取回输入/)
      // A second unanswered submit; a resubscribe that omits it retires the local row.
      const second = store.send(tab.id,'again')
      await fail(Methods.SessionSubmit,'unknown')
      await second
      await flush()
      expect(w.text()).toMatch(/Outcome unconfirmed|结果未确认/)
      const sync = store.resubscribe(tab)
      await reply(Methods.SessionSubscribe,snapshot('h',8,[],{logicalId:'L',activeRoute:'r'}))
      await sync
      await flush()
      expect(w.text()).not.toMatch(/Outcome unconfirmed|结果未确认/)
      expect(count()).toBe(2)
    } finally { w.unmount() }
  })

  it('replaces pending membership on resubscribe; a late lookup cannot resurrect a row', async () => {
    const remote = {operationId:'remote',logicalId:'L',state:'accepted',reason:'terminal_unknown',seq:5}
    const {tab,store,reply,submitId,sock} = await routeSetup({pendingOperations:[remote]})
    const w = await mountRouteStatus(tab)
    try {
      expect(w.text()).toMatch(/Check receipt|查询回执/)
      const check = store.queryReceipt(tab,remote.operationId)
      const sync = store.resubscribe(tab)
      await reply(Methods.SessionSubscribe,snapshot('h',8,[],{logicalId:'L',activeRoute:'r'}))
      await sync
      await reply(Methods.OperationsGet,remote)
      await check
      sock().event('session.operationChanged',{...remote,state:'queued',seq:2})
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

  it('acknowledges only the confirmed ID and does not submit or resume',async () => {
    const op = {operationId:'uncertain',logicalId:'L',state:'unknown'}
    const {store,tab,reply,count,connection,sock} = await routeSetup({pendingOperations:[op]})
    tab.receipt = op
    const ack = store.acknowledgeReceipt(tab,op.operationId,connection.connection.generation)
    expect((await reply(Methods.OperationsAcknowledge,{...op,state:'acknowledged'})).params).toEqual({operationId:'uncertain'})
    await ack
    expect(tab.receipt).toBeUndefined()
    expect(store.pendingOperations(tab)).toEqual([])
    expect(count()).toBe(0)
    expect(sock().methods()).not.toContain(Methods.SessionResumePending)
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
      session: 'h', intent: 'next', text: 'look', routeId: 'r', thinking: 'high', speed: 'fast', images,
    })
    await reply(Methods.SessionModels, { ...preview, routes: [{ ...route, speeds: ['normal'] }] })
    await refresh
    await fail(Methods.SessionSubmit, 'unavailable', 'unsupported_speed')
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('look')
    expect(tab.receipt).toBeUndefined()
    expect((await import('@/stores/queuedInput')).returned[tab.id]).toEqual(images)
    expect(pending(Methods.OperationsGet)).toBeUndefined()
    expect(sock().methods().filter(m => m === Methods.SessionModels || m === Methods.ModelsPreview)).toEqual([Methods.SessionModels])
    expect(count()).toBe(1)
  })

  it('returns body and RAM images on explicit admission refusal reasons', async () => {
    const { tab, store, fail, count, pending } = await routeSetup()
    const { returned } = await import('@/stores/queuedInput')
    const reasons = [
      'binding_closing', 'settings_pending', 'unlocated_cwd', 'identity_pending', 'history_unavailable',
      'binding_changed', 'model_catalog_timeout', 'history_checkpoint_unverified', 'not_primary_store', 'unverified_identity',
    ]
    const images = [{ mimeType: 'image/png', data: 'AAAA' }]
    for (let i = 0; i < reasons.length; i++) {
      tab.draft = ''
      delete returned[tab.id]
      const sent = store.send(tab.id, 'my message', { images })
      await fail(Methods.SessionSubmit, 'unavailable', reasons[i])
      expect(await sent, reasons[i]).toBe(false)
      expect(tab.draft, reasons[i]).toBe('my message')
      expect(returned[tab.id], reasons[i]).toEqual(images)
      expect(pending(Methods.OperationsGet), reasons[i]).toBeUndefined()
      expect(count(), reasons[i]).toBe(i + 1)
    }
  })

  it.each(['no such session','session closed'])('restores on a missing submit handle: %s',async message => {
    const {tab,store,fail,count,pending} = await routeSetup()
    const sent = store.send(tab.id,'not dispatched')
    await fail(Methods.SessionSubmit,'not_found','',message)
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('not dispatched')
    expect(pending(Methods.OperationsGet)).toBeUndefined()
    expect(count()).toBe(1)
  })

  it('does not restore on an opaque submit not_found and lookup miss', async () => {
    const {tab,store,fail,count,submitId} = await routeSetup()
    const sent = store.send(tab.id,'ambiguous',{images:[{mimeType:'image/png',data:'AAAA'}]})
    const id = submitId()
    await fail(Methods.SessionSubmit,'not_found')
    expect(await sent).toBe(false)
    await fail(Methods.OperationsGet,'not_found')
    expect(tab.draft).toBe('')
    expect((await import('@/stores/queuedInput')).returned[tab.id]).toBeUndefined()
    const queue = await import('@/stores/queuedInput')
    expect(queue.queuedIds('L')).toEqual([id])
    tab.draft = 'later'
    queue.recoverMissingInput(tab, id)
    queue.recoverMissingInput(tab, id)
    expect(tab.draft).toBe('ambiguous\nlater')
    expect(queue.returned[tab.id]).toEqual([{mimeType:'image/png',data:'AAAA'}])
    expect(queue.queuedIds('L')).toEqual([])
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
    function expectCreationLookup(sock: FakeSocket, operationId: string) {
      expect(sock.methods().filter(m => m.startsWith('session.') || m === Methods.ModelsPreview || m === Methods.OperationsGet))
        .toEqual([Methods.OperationsGet])
      expect(sock.request(Methods.OperationsGet)?.params).toEqual({ operationId })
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
      expect(env.pending(Methods.SessionNew)?.params).toMatchObject({ cwd: '/p', creationId: tab.creationId, routeId: 'r' })
      return { ...env, state, tab, sent, submit }
    }

    const projects = [{ name: 'Alpha', cwd: '/alpha' }, { name: 'Beta', cwd: '/beta' }]
    const checkout = { projectCwd: '/alpha', cwd: '/alpha-tree' }

    it.each(['unknown', 'refusal'])('keeps the original checkout across project selection and reload on %s', async phase => {
      const first = await bootTestPage({}, { projects })
      const draft = first.sessions.newDraft()
      expect(first.sessions.setDraftWorktree(draft, checkout.cwd)).toBe(true)
      await declareModels(draft)
      const sent = first.sessions.send(draft.id, 'for Alpha')
      expect(first.pending(Methods.ModelsPreview)).toBeUndefined()
      expect(first.pending(Methods.SessionNew)?.params).toMatchObject(checkout)
      first.workspace.selectProject(projects[1])
      await flush()
      if (phase === 'refusal') await first.fail(Methods.SessionNew, 'bad_request')
      const saved = JSON.parse(localStorage.getItem(key)!)
      expect(saved.fresh).toBeUndefined()
      expect(saved.creations).toMatchObject([{ ...checkout, data: { draft: 'for Alpha' } }])
      if (phase === 'refusal') expect(saved.creations[0].data.receipt).toBeUndefined()
      else expect(saved.creations[0].data.receipt).toMatchObject({ operationId: draft.creationId, state: 'creating' })
      first.connection.disconnect()
      expect(await sent).toBe(false)

      const page = await bootTestPage({}, { projects, keepStorage: true })
      const recovered = page.sessions.sessions.tabs.find(t => t.draft === 'for Alpha')!
      if (phase === 'unknown') {
        expect(page.pending(Methods.OperationsGet)?.params).toEqual({ operationId: draft.creationId })
        await page.reply(Methods.OperationsGet, { operationId: draft.creationId, logicalId: '', state: 'not_written' })
        expect(page.sock().methods().filter(m => m.startsWith('session.') || m === Methods.ModelsPreview)).toEqual([])
      } else expectNoReplay(page.sock())
      expect(recovered).toMatchObject({ ...checkout, sending: false, creationReleased: true })
      expect(recovered.receipt).toBeUndefined()
      expect(page.sessions.newDraft()).toMatchObject({ cwd: '/beta', draft: '' })
      await declareModels(recovered)
      const retry = page.sessions.send(recovered.id, recovered.draft)
      expect(page.pending(Methods.SessionNew)?.params).toMatchObject(checkout)
      page.connection.disconnect()
      await retry
    })

    it('keeps exact linked input and newer edits on daemon bad_request', async () => {
      const { store, pending, sock, fail } = await setup({ defaultCwd: '/p' })
      const state = await import('@/features/composer/state')
      state.installComposerState()
      const { submit } = await import('@/features/composer/actions')
      const draft = store.newDraft('/p')
      store.setDraftWorktree(draft, '/tree')
      draft.draft = '  exact input\n'
      draft.staged.routeId = 'r'
      state.updateImages(draft, [image])
      await declareModels(draft)
      const sent = submit(draft, draft.draft)
      expect(sock().methods()).not.toContain(Methods.WorktreesList)
      expect(pending(Methods.SessionNew)?.params).toMatchObject({ cwd: '/tree', projectCwd: '/p' })
      draft.draft = 'later'
      await fail(Methods.SessionNew, 'bad_request')
      expect(await sent).toBe(false)
      expect(store.newDraft('/p')).toBe(draft)
      expect(draft).toMatchObject({ cwd: '/tree', projectCwd: '/p', draft: '  exact input\n\nlater', staged: { routeId: 'r' }, sending: false, pending: '' })
      expect(draft.creationId).toBeUndefined()
      expect(draft.receipt).toBeUndefined()
      expect(state.attachmentsOf(draft.id)).toEqual([image])
      expect(store.setDraftWorktree(draft, '/p')).toBe(true)
      expect(sock().methods().filter(m => m === Methods.SessionNew || m === Methods.SessionSubmit)).toEqual([Methods.SessionNew])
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

    it('recovers a refused worktree creation without taking a replacement project draft', async () => {
      const { store, fail } = await setup()
      const first = store.newDraft('/p')
      store.setDraftWorktree(first, '/tree')
      await declareModels(first)
      const sent = store.send(first.id, 'original')
      store.newDraft('/p').draft = 'replacement'
      await fail(Methods.SessionNew, 'bad_request')
      expect(await sent).toBe(false)
      expect(store.setDraftWorktree(first, '/other')).toBe(false)
      expect(store.newDraft('/p').draft).toBe('replacement')
      const page = await setup({}, true)
      const recovered = page.store.sessions.tabs.find(t => t.draft === 'original')!
      expect(recovered).toMatchObject({ projectCwd: '/p', cwd: '/tree', creationReleased: true })
      expect(page.store.newDraft('/p').draft).toBe('')
      expectNoReplay(page.sock())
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
      expect(tab.creationId).toBeUndefined()
      expect(tab.receipt).toBeUndefined()
      expect(state.attachmentsOf(tab.id)).toEqual([image])
      await env.reply(Methods.ModelsPreview, preview)
      await loading
      expect(env.sock().methods().filter(m => m === Methods.ModelsPreview)).toHaveLength(1)
      expect(env.pending(Methods.SessionModels)).toBeUndefined()
      expect(tab.creationId).toBeUndefined()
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

    it('keeps a separate blank and the original images on creation refusal', async () => {
      const env = await start()
      const blank = env.store.newDraft('/p')
      await flush()
      expect(env.state.attachmentsOf(blank.id)).toEqual([])
      expect(env.state.attachmentsOf(env.tab.id)).toEqual([image])
      await env.fail(Methods.SessionNew, 'bad_request')
      expect(await env.sent).toBe(false)
      expect(env.state.attachmentsOf(env.tab.id)).toEqual([image])
      expect(env.store.newDraft('/p')).toBe(blank)
      const page = await setup({}, true)
      expect(page.store.newDraft('/p').draft).toBe('')
      const recovered = page.store.sessions.tabs.find(t => t.draft === 'first')!
      expect(recovered.receipt).toBeUndefined()
      expectNoReplay(page.sock())
      await declareModels(recovered)
      const retry = page.store.send(recovered.id, recovered.draft)
      expect(page.pending(Methods.SessionNew)?.params).not.toMatchObject({ creationId: env.tab.creationId })
      await page.fail(Methods.SessionNew, 'bad_request')
      await retry
    })

    it.each(['bad_request', 'unknown'])('isolates a routed session.new draft on %s without replay', async code => {
      const env = await start()
      const second = env.store.newDraft('/p')
      expect(env.state.attachmentsOf(second.id)).toEqual([])
      second.draft = 'second'
      expect(localStorage.getItem(key)).toContain('first')
      const id = env.tab.creationId!
      await env.fail(Methods.SessionNew, code)
      expect(await env.sent).toBe(false)
      expect(env.tab.draft).toBe('first')
      expect(env.state.attachmentsOf(env.tab.id)).toEqual([image])
      expect(env.store.newDraft('/p')).toBe(second)
      expect(env.sock().methods().filter(m => m.startsWith('session.'))).toEqual([Methods.SessionNew])
      env.connection.disconnect()
      await startTestDaemon(env.connection, env.sock)
      const first = env.store.sessions.tabs.find(t => t.draft === 'first')!
      expect(env.state.attachmentsOf(first.id)).toEqual([image])
      expect(env.store.newDraft('/p').draft).toBe('second')
      if (code === 'unknown') {
        // Reconnect may query the unresolved creation, but must not replay it.
        expectCreationLookup(env.sock(), id)
        await env.reply(Methods.OperationsGet, { operationId: id, logicalId: 'L', state: 'not_written' })
        expect(env.pending(Methods.SessionNew)).toBeUndefined()
        expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
      } else expectNoReplay(env.sock())
      await declareModels(first, [{ ...route, thinking: [] }])
      const retry = env.submit(first, first.draft)
      expect(env.pending(Methods.SessionNew)?.params).toEqual({ cwd: '/p', routeId: 'r', creationId: expect.any(String) })
      expect(first.creationId).not.toBe(id)
      await env.reply(Methods.SessionNew, { session: { session: 'h', logicalId: 'L', cwd: '/p' } })
      await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], { ...routedMeta, file: '/p/one', cwd: '/p' }))
      expect(first.creationId).toBeUndefined()
      expect(env.pending(Methods.SessionSubmit)?.params).toMatchObject({ text: 'first', images: [{ data: image.data }] })
      await env.reply(Methods.SessionSubmit, { operationId: first.receipt!.operationId, logicalId: 'L', state: 'completed' })
      expect(await retry).toBe(true)
      expect(env.state.attachmentsOf(first.id)).toEqual([])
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

    it.each(['quota', 'private'])('keeps a split draft and images across daemons on storage failure: %s', async mode => {
      const text = mode === 'quota' ? 'first' : ''
      const env = await start(text)
      const storage = window.localStorage
      const stale = storage.getItem(key)
      const denied = vi.spyOn(window, 'localStorage', 'get')
      if (mode === 'private') denied.mockImplementation(() => { throw new Error('private mode') })
      else denied.mockReturnValue(Object.create(storage, {
        setItem: { value() { throw new DOMException('full', 'QuotaExceededError') } },
      }))
      try {
        const second = env.store.newDraft('/p')
        second.draft = 'old'
        await vi.advanceTimersByTimeAsync(300)
        second.draft = 'latest'
        await startTestDaemon(env.connection, env.sock, {}, 'ws://127.0.0.1:8766/ws')
        expect(await env.sent).toBe(false)
        expect(storage.getItem(key)).toBe(stale)
        expect(env.store.newDraft('/p').draft).toBe('')
        expect(env.store.sessions.tabs.some(t => t.creationId)).toBe(false)
        await startTestDaemon(env.connection, env.sock)
        const other = env.store.newDraft('/p')
        expect(other.draft).toBe('latest')
        expect(env.state.attachmentsOf(other.id)).toEqual([])
        const first = env.store.sessions.tabs.find(t => t.creationId)!
        expect(first.draft).toBe(text)
        expect(env.state.attachmentsOf(first.id)).toEqual([image])
        expectCreationLookup(env.sock(), env.tab.creationId!)
      } finally { denied.mockRestore() }
      env.connection.disconnect()
      expect(localStorage.getItem(key)).not.toContain(image.data)
    })

    it('keeps image-only input separate through a same-page disconnect during creation', async () => {
      const env = await start('')
      env.store.newDraft('/p').draft = 'second'
      env.connection.disconnect()
      await env.sent
      expect(localStorage.getItem(key)).not.toContain(image.data)
      await startTestDaemon(env.connection, env.sock)
      const other = env.store.newDraft('/p')
      await flush()
      expect(other.draft).toBe('second')
      expect(env.state.attachmentsOf(other.id)).toEqual([])
      const first = env.store.sessions.tabs.find(t => t.cwd === '/p' && t !== other)!
      expect(env.state.attachmentsOf(first.id)).toEqual([image])
      expectCreationLookup(env.sock(), env.tab.creationId!)
    })

    it('claims a starting live row once when the draft receives its stable ID', async () => {
      const env = await start()
      const key = storageKey('daemon', URL, 'active')
      const info = { session: 'h', cwd: '/p', status: 'idle', phase: 'starting' }
      env.sock().event('sessions.live', { sessions: [info] })
      await flush()
      expect(env.store.activeTabs.value).toHaveLength(1)
      expect(localStorage.getItem(key)).toBeNull()
      await env.reply(Methods.SessionNew, { session: { ...info, logicalId: 'L', modified: 80 } })
      expect(env.store.activeTabs.value.map(t => t.id)).toEqual([env.tab.id])
      expect(JSON.parse(localStorage.getItem(key)!)).toEqual([{ logicalId: 'L', at: 80 }])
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

    it.each(['open', 'closed', 'alias'])('preserves both drafts on a delayed bound receipt (target %s)', async mode => {
      const env = await start()
      await env.fail(Methods.SessionNew, 'unknown')
      expect(await env.sent).toBe(false)
      const id = env.tab.creationId!
      const lookup = env.store.queryReceipt(env.tab)
      const target = { session: 'h', logicalId: 'L', cwd: '/p' }
      const bound = { operationId: id, logicalId: 'L', state: 'bound' }
      const view = mode === 'alias' ? { session: 'h', file: '/p/file', cwd: '/p' } : target
      if (mode === 'alias') await env.reply(Methods.OperationsGet, bound)
      const other = env.store.openSession(view)!
      await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], { ...view, logicalId: target.logicalId }))
      other.draft = 'later edit'
      const second = { ...image, id: 'two', name: 'second.png' }
      env.state.updateImages(other, [second])
      if (mode === 'closed') env.store.closeSession(other.id)
      if (mode !== 'alias') await env.reply(Methods.OperationsGet, bound)
      if (mode !== 'open') await env.reply(Methods.SessionOpen, { session: target })
      if (mode === 'closed') await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], target))
      await lookup
      const reopened = env.store.openSession(view)!
      expect(reopened.draft).toBe('later edit')
      expect(env.state.attachmentsOf(reopened.id)).toEqual([second])
      expect(env.store.getTab(env.tab.id)?.draft).toBe('first')
      expect(env.state.attachmentsOf(env.tab.id)).toEqual([image])
      expect(env.sock().methods()).not.toContain(Methods.SessionSubmit)
      env.connection.disconnect()
      const page = await setup({}, true)
      expect(page.store.openSession({ ...view, logicalId: target.logicalId })?.draft).toBe('later edit')
      expect(page.store.sessions.tabs.find(t => t.creationId === id)).toMatchObject({ draft: 'first', creationReleased: true })
      expectNoReplay(page.sock())
    })

    it('restores a delayed bound receipt into a free session without submitting', async () => {
      const env = await start()
      await env.fail(Methods.SessionNew, 'unknown')
      await env.sent
      const lookup = env.store.queryReceipt(env.tab)
      const target = { session: 'h', logicalId: 'L', cwd: '/p' }
      await env.reply(Methods.OperationsGet, { operationId: env.tab.creationId, logicalId: 'L', state: 'bound' })
      await env.reply(Methods.SessionOpen, { session: target })
      await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], target))
      await lookup
      expect(env.store.tabByLogicalId('L')).toBe(env.tab)
      expect(env.tab.draft).toBe('first')
      expect(env.state.attachmentsOf(env.tab.id)).toEqual([image])
      expect(env.sock().methods()).not.toContain(Methods.SessionSubmit)
    })

    it('checks a persisted creation independently of New and does not release it on a lookup miss', async () => {
      localStorage.clear()
      const receipt = { operationId: 'old', state: 'create_unknown', logicalId: '' }
      localStorage.setItem(key, JSON.stringify({ v: 3, creations: [{ cwd: '/p', id: 'old', data: { draft: 'old text', receipt } }] }))
      const page = await setup({}, true)
      expect(page.pending(Methods.OperationsGet)?.params).toMatchObject({ operationId: 'old' })
      await page.fail(Methods.OperationsGet, 'not_found')
      const old = page.store.sessions.tabs.find(t => t.creationId === 'old')!
      expect(page.store.newDraft('/p').draft).toBe('')
      const saved = JSON.parse(localStorage.getItem(key)!)
      expect(saved.fresh).toBeUndefined()
      expect(saved.creations.map((c: {id: string}) => c.id)).toEqual(['old'])
      expect(await page.store.send(old.id, old.draft)).toBe(false)
      expect(page.sock().methods()).not.toContain(Methods.ModelsPreview)
      expect(page.sock().methods()).not.toContain(Methods.SessionNew)
      expect(page.sock().methods()).not.toContain(Methods.SessionSubmit)
    })
  })

  it.each(['not_written', 'discarded_empty'])('releases a draft after definitive creation result %s', async state => {
    const env = await setup()
    const tab = env.store.newDraft('/p')
    await declareModels(tab)
    const sent = env.store.send(tab.id,'first')
    await env.fail(Methods.SessionNew,'unknown')
    await sent
    const lookup = env.store.queryReceipt(tab)
    await env.reply(Methods.OperationsGet,{operationId:tab.creationId, logicalId:'L', state, seq:8})
    await lookup
    expect(tab.creationId).toBeUndefined()
    expect(tab.receipt).toBeUndefined()
    expect(tab.draft).toBe('first')
    expect(env.pending(Methods.SessionNew)).toBeUndefined()
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
  })

  it('keeps creation recovery separate when a new draft predates a no-write receipt', async () => {
    const env = await setup()
    const first = env.store.newDraft('/p')
    await declareModels(first)
    const sent = env.store.send(first.id,'first')
    await env.fail(Methods.SessionNew,'unknown')
    await sent
    const id = first.creationId
    env.store.newDraft('/p').draft = 'second'
    const lookup = env.store.queryReceipt(first)
    await env.reply(Methods.OperationsGet,{operationId:id,logicalId:'L',state:'not_written'})
    await lookup
    expect(env.store.newDraft('/p').draft).toBe('second')
    const page = await setup({},true)
    expect(page.store.newDraft('/p').draft).toBe('')
    const recovered = page.store.sessions.tabs.find(t => t.draft === 'first')!
    await declareModels(recovered)
    const retry = page.store.send(recovered.id,recovered.draft)
    expect(page.pending(Methods.SessionNew)?.params).not.toMatchObject({creationId:id})
    await page.fail(Methods.SessionNew,'bad_request')
    await retry
  })

  it('withdraws manual retrieval when delivery is confirmed after a lookup miss', async () => {
    const {tab,store,fail,reply,submitId} = await routeSetup()
    const sent = store.send(tab.id,'original')
    const id = submitId()
    await fail(Methods.SessionSubmit,'not_found')
    await sent
    await fail(Methods.OperationsGet,'not_found')
    expect(tab.missingReceipts?.has(id)).toBe(true)
    const lookup = store.queryReceipt(tab,id)
    await reply(Methods.OperationsGet,{operationId:id,logicalId:'L',state:'accepted'})
    await lookup
    expect(tab.missingReceipts?.has(id)).toBe(false)
    const queue = await import('@/stores/queuedInput')
    queue.recoverMissingInput(tab,id)
    expect(tab.draft).toBe('')
    expect(queue.queuedIds('L')).toEqual([])
  })

  it.each([[false, 'low'], [true, 'low'], [false, undefined]] as const)('steers the accepted turn immediately without speed (cached: %s, effort: %s)', async (cached, activeThinking) => {
    const { store, tab, sock, reply, pending, submitId } = await routeSetup({
      busy: true, intents: ['steer', 'next'], activeThinking, thinking: 'high',
    }, { cached })
    const { rememberSpeed } = await import('@/stores/routes')
    rememberSpeed(route, 'fast')
    const sent = store.send(tab.id, 'redirect', { behavior: 'steer' })
    expect(pending(Methods.SessionSubmit)?.params).toEqual({
      operationId: submitId(), session: 'h', intent: 'steer', text: 'redirect', routeId: 'r', ...(activeThinking ? { thinking: activeThinking } : {}),
    })
    expect(sock().methods()).not.toContain(Methods.SessionModels)
    expect(sock().methods()).not.toContain(Methods.ModelsPreview)
    await reply(Methods.SessionSubmit, { logicalId: 'L', operationId: submitId(), state: 'accepted' })
    expect(await sent).toBe(true)
  })

  it('explicit busy Steer remains strict when only next is offered',async () => {
    const {store,tab,count} = await routeSetup({busy:true,intents:['next']})
    tab.draft = 'steer'
    expect(await store.send(tab.id,'steer',{behavior:'steer'})).toBe(false)
    expect(count()).toBe(0)
    expect(tab.draft).toBe('steer')
  })

  it.each(['accepted','completed'])('settles lost reply by ID (%s), without editing a later identical draft',async state => {
    const {store,tab,reply,fail,count,submitId} = await routeSetup()
    const sent = store.send(tab.id,'original')
    const id = submitId()
    await fail(Methods.SessionSubmit,'unknown')
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('')
    store.setDraft(tab.id,'original')
    const check = store.queryReceipt(tab,id)
    await reply(Methods.OperationsGet,{operationId:id,logicalId:'L',state})
    await check
    expect(tab.draft).toBe('original')
    expect((await import('@/stores/queuedInput')).queuedIds('L')).toEqual([])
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
    await reply(Methods.SessionSubmit,{operationId:id,logicalId:'L',state:'queued',seq:1})
    expect(await next).toBe(true)
    expect(tab.operations!.size).toBeLessThanOrEqual(131)
    expect(tab.operations?.get('late')?.state).toBe('completed')
    expect(tab.operations?.get(id)?.state).toBe('completed')
    sock().event('session.operationChanged',{...unknown,state:'queued',seq:1})
    expect(tab.operations?.get(unknown.operationId)).toEqual(unknown)
    expect(store.pendingOperations(tab)).toEqual([])
    const failed = {...unknown,state:'failed',seq:3,reason:'not_dispatched'}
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
    await reply(Methods.SessionSubmit,{operationId:id,logicalId:'L',state:'cancelled'})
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
    await reply(Methods.SessionSubmit,{...op,state:'queued',seq:seq?1:undefined})
    await Promise.all([check,sent])
    expect(tab.receipt).toBeUndefined()
    expect(tab.operations?.get(op.operationId)?.state).toBe('completed')
    expect(tab.draft).toBe('')
  })

  it.each(['writer_closed','writer_unavailable'])('does not restore an unknown receipt with reason %s',async reason => {
    const {store,tab,reply,submitId,count} = await routeSetup()
    const sent = store.send(tab.id,'body',{images:[{mimeType:'image/png',data:'AAAA'}]})
    await reply(Methods.SessionSubmit,{operationId:submitId(),logicalId:'L',state:'unknown',reason})
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('')
    expect((await import('@/stores/queuedInput')).returned[tab.id]).toBeUndefined()
    expect(count()).toBe(1)
  })

  const unsentOutcomes = ['cancelled','interrupted_unsent','writer_unavailable','not_dispatched','dispatch_fenced','settings_unconfirmed','not_accepted',
    'writer_closed','handoff_required','route_unavailable','unsupported_images','unsupported_speed','active_route_mismatch','dispatch_paused']
  it.each([...unsentOutcomes,'turn_failed','interrupted','unrecognized'])('recovers only unsent RAM input when storage fails (%s)',async outcome => {
    const {store,tab,reply,submitId,sock,count} = await routeSetup()
    const disk = window.localStorage
    const spy = vi.spyOn(window,'localStorage','get').mockImplementation(()=>{throw new Error('private mode')})
    try {
      const images = [{mimeType:'image/png',data:'AAAA'}]
      const sent = store.send(tab.id,'body',{images})
      const op = {operationId:submitId(),logicalId:'L'}
      await reply(Methods.SessionSubmit,{...op,state:'queued'})
      await sent
      const cancelled = ['cancelled','interrupted_unsent'].includes(outcome)
      const unsent = unsentOutcomes.includes(outcome)
      sock().event('session.operationChanged',{...op,state:cancelled?outcome:'failed',reason:cancelled?'':outcome})
      await flush()
      const { returned } = await import('@/stores/queuedInput')
      expect(spy).toHaveBeenCalled()
      expect(disk.getItem(storageKey('daemon',URL,'queued-input'))).toBeNull()
      expect(returned[tab.id] ?? []).toEqual(unsent?images:[])
      expect(tab.draft).toBe(unsent?'body':'')
      expect(count()).toBe(1)
      expect(tab.receipt).toBeUndefined()
    } finally {spy.mockRestore()}
  })

  it('keeps one first user echo from the Dashboard through creation and delayed history', async () => {
    const {store, reply, pending, sock} = await setup()
    const tab = store.newDraft('/p')
    expect(store.isEmptyTab(tab)).toBe(true)
    await declareModels(tab)
    const sent = store.send(tab.id, 'hello')
    const check = () => {
      expect(store.isEmptyTab(tab)).toBe(false)
      expect(tab.firstEcho?.text).toBe('hello')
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
    sock().event('session.patch',{session:'h',revision:2,items:{start:0,items:[{id:'u',role:'user',text:'hello'}]}})
    await flush()
    expect(tab.firstEcho).toBeUndefined()
    expect(tab.snapshot?.items).toHaveLength(1)
    expect(store.isEmptyTab(tab)).toBe(false)
  })

  describe('later idle routed sends keep a user echo until the native item', () => {
    const history = [{id:'a',role:'assistant',text:'a'},{id:'u0',role:'user',text:'hello'},{id:'b',role:'assistant',text:'b'}]
    async function ready() {
      const env = await setup()
      const tab = env.store.openSession({session:'h',logicalId:'L',cwd:'/p'})!
      await env.reply(Methods.SessionSubscribe,{...snapshot('h',1,history,{logicalId:'L',activeRoute:'r'}),itemBase:10})
      await declareModels(tab)
      const user = (rev: number) => env.sock().event('session.patch',{session:'h',revision:rev,items:{start:13,items:[{id:'u1',role:'user',text:'hello',images:[{data:'x',mimeType:'image/png'}]}]}})
      return {...env, tab, user, submitId: () => (env.pending(Methods.SessionSubmit)?.params as {operationId:string}).operationId}
    }

    for (const nativeFirst of [false, true]) it(nativeFirst ? 'native item before ACK' : 'native item after ACK', async () => {
      const {store, tab, reply, sock, user, submitId} = await ready()
      const images = [{data:'x',mimeType:'image/png'}]
      const sent = store.send(tab.id, 'hello', {images})
      expect(tab.firstEcho).toMatchObject({text:'hello', images, from:13})
      await flush()
      const id = submitId()
      expect(tab.firstEcho?.operationId).toBe(id)
      // A real older page with the same text, then a later patch, does not settle it.
      const { loadOlder } = await import('@/stores/sessionHistory')
      const page = loadOlder(tab)
      await reply(Methods.SessionHistory,{revision:1,itemBase:8,items:[{id:'u-old',role:'user',text:'hello'},{id:'x',role:'assistant',text:'x'}]})
      expect(await page).toBe(true)
      expect(tab.snapshot?.itemBase).toBe(8)
      sock().event('session.patch',{session:'h',revision:2,deltas:[{index:12,id:'b',text:'!'}]})
      await flush()
      expect(tab.snapshot?.items.at(-1)?.text).toBe('b!')
      expect(tab.firstEcho?.text).toBe('hello')
      if (nativeFirst) {
        user(3)
        await flush()
        expect(tab.firstEcho).toBeUndefined()
      }
      await reply(Methods.SessionSubmit,{operationId:id,logicalId:'L',state:'accepted',seq:5})
      await sent
      if (!nativeFirst) {
        expect(tab.firstEcho?.text).toBe('hello')
        user(3)
        await flush()
      }
      expect(tab.firstEcho).toBeUndefined()
      expect(tab.snapshot?.items.filter(it => it.role === 'user' && it.text === 'hello')).toHaveLength(3)
    })

    it('replaces a waiting echo on the next send and drops it once its operation leaves pending', async () => {
      const {store, tab, reply, sock, submitId} = await ready()
      const meta = (ops: unknown[], revision: number) => sock().event('session.patch',{session:'h',revision,meta:{...tab.snapshot!.meta,pendingOperations:ops}})
      const sent = store.send(tab.id, 'hello')
      await flush()
      const first = {operationId:submitId(),logicalId:'L',state:'accepted',intent:'next',seq:5}
      await reply(Methods.SessionSubmit,first)
      await sent
      meta([first], 2)
      await flush()
      expect(tab.firstEcho).toMatchObject({operationId:first.operationId, text:'hello'})
      const again = store.send(tab.id, 'again')
      expect(tab.firstEcho).toMatchObject({text:'again', from:13})
      await flush()
      const second = {operationId:submitId(),logicalId:'L',state:'accepted',intent:'next',seq:5}
      // A meta frame published while the submit is in flight does not clear it.
      meta([first], 3)
      await flush()
      expect(tab.firstEcho?.text).toBe('again')
      await reply(Methods.SessionSubmit,second)
      await again
      meta([second], 4)
      await flush()
      expect(tab.firstEcho?.operationId).toBe(second.operationId)
      meta([], 5)
      await flush()
      expect(tab.firstEcho).toBeUndefined()
    })

    it('drops the echo when the input is not sent or only queued', async () => {
      const {store, tab, reply, fail, submitId} = await ready()
      const sent = store.send(tab.id, 'hello')
      await flush()
      await fail(Methods.SessionSubmit,'unavailable','reconciliation_required')
      await sent
      expect(tab.firstEcho).toBeUndefined()
      const queued = store.send(tab.id, 'again')
      await flush()
      expect(tab.firstEcho?.text).toBe('again')
      await reply(Methods.SessionSubmit,{operationId:submitId(),logicalId:'L',state:'queued',intent:'next',seq:1})
      await queued
      expect(tab.firstEcho).toBeUndefined()
    })

    it('shows no echo for a steer', async () => {
      const {store, tab} = await ready()
      tab.snapshot!.meta.busy = true
      tab.snapshot!.meta.intents = ['steer']
      void store.send(tab.id, 'hello', {behavior:'steer'})
      expect(tab.firstEcho).toBeUndefined()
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
    expect(store.activeTabs.value.map(tab => tab.logicalId)).toEqual(['L', 'live'])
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
    expect(store.activeTabs.value).toEqual([])
    expect(store.tabByLogicalId('pending')?.draft).toBe('later')
    expect(pending(Methods.SessionOpen)).toBeUndefined()
    expect(pending(Methods.SessionSubmit)).toBeUndefined()
    expect(pending(Methods.SessionSubscribe)).toBeUndefined()
  })

  async function parkTitles(ids: string[]) {
    const env = await setup()
    for (const logicalId of ids) {
      env.store.openSession({ logicalId, session: logicalId, cwd: '/agent' })
      await env.reply(Methods.SessionSubscribe, snapshot(logicalId, 1, [], { logicalId, cwd: '/agent' }))
    }
    env.store.newDraft()
    await flush()
    env.store.sweep(Date.now() + env.store.IDLE_KEEP_MS + 1)
    expect(env.store.activeTabs.value.map(tab => tab.phase)).toEqual(ids.map(() => 'parked'))
    return env
  }

  it('prunes vanished parked rows but preserves their drafts, untitled rows and unresolved operations', async () => {
    const { store, reply } = await parkTitles(['gone','untitled','pending'])
    store.tabByLogicalId('gone')!.draft = 'unsent'
    store.tabByLogicalId('pending')!.receipt = { operationId: 'op', logicalId: 'pending', state: 'send_attempting' }
    await vi.advanceTimersByTimeAsync(160)
    await reply(Methods.SessionsList, { sessions: [{ logicalId: 'untitled' }] })
    expect(store.activeTabs.value.map(tab => tab.logicalId)).toEqual(['pending','untitled'])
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
      expect(store.activeTabs.value.map(tab => tab.logicalId)).toEqual(['a'])
    }
    sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(160)
    store.activate(store.activeTabs.value[0].id)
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
    expect(store.sessions.tabs.find(t => t.draft === 'main only')).toMatchObject({ cwd: '/p', creationReleased: true })
  })

  it('retires a deleted logical session when reopening the viewed tab and recovers its text', async () => {
    localStorage.clear()
    localStorage.setItem(storageKey('daemon', URL, 'views:v3'), JSON.stringify({
      v: 3, drafts: { 'logical:gone': { draft: 'unsent', at: 1 } },
      viewed: 'gone', logicalTabs: [{ logicalId: 'gone', cwd: '/p' }],
    }))
    const { store, fail } = await setup({}, true)
    await fail(Methods.SessionOpen, 'not_found')
    expect(store.activeTabs.value).toEqual([])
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
    expect(pending(Methods.SessionsList)?.params).toEqual({ logicalIds: ['b','a'], indexed: true })
    await reply(Methods.SessionsList, { sessions: [
      { logicalId: 'b', firstMessage: 'Second task' }, { logicalId: 'a', name: 'First task' },
      { logicalId: 'unrelated', name: 'Do not use this' },
    ] })
    expect(store.activeTabs.value.map(store.tabTitle)).toEqual(['Second task','First task'])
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
    const tab = store.activeTabs.value[0]
    expect(store.tabTitle(tab)).toBe('A real title')
    expect(summaryTitle({logicalId:'opaque',file:'',nativeId:'native',cwd:'/p',modified:0})).not.toMatch(/opaque|native/)
  })

  it('keeps a first-turn approval visible before any transcript item', async () => {
    const { tab, store } = await routeSetup({ dialogs: [{ id: 'approval', method: 'confirm', created: 1 }] })
    expect(tab.pending).toBe('')
    expect(tab.snapshot?.items).toEqual([])
    expect(store.isEmptyTab(tab)).toBe(false)
  })

  it.each([
    {intents:['steer','next']},
    {file:'/pi',intents:['next']},
    {intents:['next']},
    {intents:['steer'],file:'/pi'},
    {intents:['steer'],file:'/pi',bindingEpoch:2,thinking:'medium'},
    {intents:['steer'],file:'/pi',activeThinking:'high'},
    {intents:['steer','next'],file:'/pi',activeRoute:''},
    {intents:['next'],file:'/pi',pendingOperations:[{logicalId:'L',operationId:'q',state:'queued',intent:'next'}]},
  ] as const)('queues busy Enter regardless of the snapshot %j',async (fields) => {
    const {tab,reply,submitId,pending} = await routeSetup({busy:true,...JSON.parse(JSON.stringify(fields))})
    const {submit} = await import('@/features/composer/actions')
    if (!tab.snapshot?.meta.activeRoute) tab.staged = { routeId: 'r' }
    const sent = submit(tab,'input')
    expect(pending(Methods.SessionSubmit)?.params).toMatchObject({intent:'next'})
    await reply(Methods.SessionSubmit,{operationId:submitId(),logicalId:'L',state:'accepted'})
    await sent
  })

  it('keeps uncertain creation separate from a new blank session; reload does not replay either',async () => {
    const env = await setup()
    const first = env.store.newDraft('/p')
    await declareModels(first, [{ ...route, backendId: 'pi', backendName: 'Pi' }])
    const sent = env.store.send(first.id,'first')
    await env.fail(Methods.SessionNew,'unknown')
    await sent
    const blank = env.store.newDraft('/p')
    expect(blank.id).not.toBe(first.id)
    expect(blank.draft).toBe('')
    env.store.setDraft(blank.id,'separate')
    await flush()
    await vi.advanceTimersByTimeAsync(300)
    expect(JSON.parse(localStorage.getItem(storageKey('daemon',URL,'views:v3'))!).fresh).toBeUndefined()
    const reloaded = await setup({},true)
    expect(reloaded.store.newDraft('/p').draft).toBe('')
    expect(reloaded.store.sessions.tabs.find(t=>t.creationId===first.creationId)?.draft).toBe('first')
    expect(reloaded.sock().methods()).not.toContain(Methods.SessionNew)
    expect(reloaded.sock().methods()).not.toContain(Methods.SessionSubmit)
  })
})

describe('guarded session stop', () => {
  const running = { logicalId: 'L', operationId: 'run', state: 'accepted' }
  const queued = { ...running, operationId: 'later', state: 'queued' }
  it('sends the observed epoch and unique accepted or send_attempting operation only on routed abort', async () => {
    const { store, tab, pending, reply, sock } = await routeSetup({ bindingEpoch: 0, pendingOperations: [running, queued] })
    tab.receipt = running // duplicate evidence for the same run
    const abort = store.abort(tab.id)
    expect(pending(Methods.SessionAbort)?.params).toEqual({ session: 'h', bindingEpoch: 0, operation: 'run' })
    await reply(Methods.SessionAbort, {}); await abort

    const attempting = { logicalId: 'L', operationId: 'req-run', state: 'send_attempting' }
    sock().event('session.patch', { session: 'h', revision: 2, meta: { ...tab.snapshot!.meta, bindingEpoch: 3, pendingOperations: [attempting, queued] } })
    tab.receipt = undefined
    const abortReq = store.abort(tab.id)
    expect(pending(Methods.SessionAbort)?.params).toEqual({ session: 'h', bindingEpoch: 3, operation: 'req-run' })
    await reply(Methods.SessionAbort, {}); await abortReq

    const steer = { logicalId: 'L', operationId: 'steer-1', state: 'send_attempting', intent: 'steer' }
    sock().event('session.patch', { session: 'h', revision: 3, meta: { ...tab.snapshot!.meta, bindingEpoch: 4, pendingOperations: [running, steer] } })
    const abortSteer = store.abort(tab.id)
    expect(pending(Methods.SessionAbort)?.params).toEqual({ session: 'h', bindingEpoch: 4, operation: 'run' })
    await reply(Methods.SessionAbort, {}); await abortSteer
  })
  it('chooses an abort target only from current daemon evidence', async () => {
    const {store, tab, pending, reply, sock} = await routeSetup()
    let revision = 1
    for (const ops of [[], [running], [{...running, reason:'terminal_unknown'}], [running, {...running,operationId:'other'}]]) {
      sock().event('session.patch',{session:'h',revision:++revision,meta:{...tab.snapshot!.meta,pendingOperations:ops}})
      tab.receipt = running // stale local copy is not membership evidence
      const abort = store.abort(tab.id)
      expect(pending(Methods.SessionAbort)?.params).toEqual(ops.length === 1 && ops[0] === running ? {session: 'h', operation:'run'} : {session: 'h'})
      await reply(Methods.SessionAbort, {}); await abort
    }
  })
  it('guards the observed binding without inferring an operation from a local receipt', async () => {
    const {store, tab, pending, reply} = await routeSetup({bindingEpoch: 2})
    tab.receipt = running
    const abort = store.abort(tab.id)
    expect(pending(Methods.SessionAbort)?.params).toEqual({session: 'h', bindingEpoch: 2})
    await reply(Methods.SessionAbort, {}); await abort
  })
  it.each(['stale_operation', 'stale_binding'])('handles an abort refused as %s without retry or draft/queue changes', async (reason) => {
    const {store, tab, sock, fail, ui} = await routeSetup({bindingEpoch: 2, pendingOperations: [running, queued]})
    store.setDraft(tab.id, 'unsent')
    const before = store.pendingOperations(tab)
    const done = store.abort(tab.id)
    const frames = sock().sent.length
    await fail(Methods.SessionAbort, 'unavailable', reason); await done
    expect(sock().sent).toHaveLength(frames)
    expect(tab.draft).toBe('unsent')
    expect(store.pendingOperations(tab)).toEqual(before)
    expect(ui.ui.toasts.at(-1)).toMatchObject({level: 'info', text: expect.stringMatching(/nothing was stopped|未停止任何内容/)})
  })
})
