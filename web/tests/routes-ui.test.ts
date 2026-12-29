import { describe, expect, it } from 'vitest'
import { chooseRoute, identity, initialRoute, newOperationId, uncertain, routeLabel } from '@/stores/routes'
import { mergeRecents, threadRows } from '@/features/sidebar/history'
import type { ModelsPreviewResult, SessionSummary } from '@/protocol/types'
import type { Tab } from '@/stores/sessions'

const rows = ['one','two'].map(id=>({routeId:'r-'+id,backendId:id,backendName:'Same',model:'m',name:'Same',provider:'p',available:true,images:false}))
const catalog = {current:{provider:'p',id:'m'},routes:rows} as ModelsPreviewResult
const tab = (staged: Tab['staged']) => ({staged}) as Tab

describe('logical routes',()=>{
  it('uses catalog order for an unstaged draft even with a partial preview',()=>{
    expect(initialRoute(catalog,tab({}))).toBe(rows[0])
    expect(initialRoute({...catalog,routes:[rows[1]]},tab({}))).toBe(rows[1])
    expect(initialRoute({...catalog,routes:[{...rows[0],available:false},rows[1]]},tab({}))).toBe(rows[1])
  })
  it('does not substitute a same-name route for a staged route',()=>{
    expect(initialRoute(catalog,tab({routeId:'missing'}))).toBeUndefined()
    expect(initialRoute(catalog,tab({routeId:'r-two'}))).toBe(rows[1])
  })
  it('prefers the exact available choice, restricted to the handoff target, without replacing a pin',()=>{
    const picked = {...rows[1],routeId:'opaque:/ A?b=1',model:'second'}
    expect(chooseRoute(tab({}),picked)).toBe(true)
    const draft = tab({})
    const full = {...catalog,routes:[...rows,picked]}
    expect(initialRoute(full,draft)).toBe(picked)
    expect(initialRoute(full,tab({routeId:'r-one'}))).toBe(rows[0])
    draft.handoffBackend = 'one'
    expect(initialRoute(full,draft)).toBe(rows[0])
    draft.handoffBackend = 'two'
    expect(initialRoute(catalog,draft)).toBe(rows[1])
    const offline = {...catalog,routes:[...rows,{...picked,available:false}]}
    expect(initialRoute(offline,draft)).toBe(rows[1])
    expect(initialRoute(offline,tab({routeId:picked.routeId}))).toBeUndefined()
    expect(initialRoute(full,draft)).toBe(picked)
    expect(draft.staged).toEqual({})
  })
  it('keeps similarly named, fileless sessions distinct through parent grouping and tab matching',()=>{
    const sessions = ['a','b'].map((logicalId,i)=>({logicalId,file:'',nativeId:'',indexName:'duplicate',nativeName:'',title:'duplicate',parentLogicalId:i?'a':'',cwd:'/project',modified:0} satisfies SessionSummary))
    const tabs = sessions.map(s=>({...s,session:'',id:'tab-'+s.logicalId}))
    const out = mergeRecents(tabs,threadRows([...sessions].reverse(),[]),[])
    expect(out.map(x=>[x.key,x.tab,x.row?.summary.logicalId])).toEqual([['id:a','tab-a','a'],['id:b','tab-b','b']])
    expect(identity(sessions[0])).not.toBe(identity(sessions[1]))
  })
  it('strips terminal and bidirectional controls from display labels only', () => {
    expect(routeLabel('\u001b[31mCodex\u001b[0m\u202eX')).toBe('Codex X')
  })
  it('fences ambiguous creation and terminal results; explicit sends have fresh independent request IDs',()=>{
    expect(uncertain({state:'create_unknown',logicalId:'L',operationId:'c'})).toBe(true)
    expect(uncertain({state:'accepted',reason:'terminal_unknown',logicalId:'L',operationId:'s'})).toBe(true)
    expect(new Set(Array.from({length:100},newOperationId)).size).toBe(100)
  })
})
