import { describe, expect, it } from 'vitest'
import { identity, initialRoute, newOperationId, uncertain, routeLabel } from '@/stores/routes'
import { mergeRecents, threadRows } from '@/features/sidebar/history'
import type { ModelsPreviewResult, SessionSummary } from '@/protocol/types'
import type { Tab } from '@/stores/sessions'

const rows = ['one','two'].map(id=>({routeId:'r-'+id,backendId:id,backendName:'Same',model:'m',name:'Same',provider:'p',available:true,images:false}))
const catalog = {current:{provider:'p',id:'m'},routes:rows} as ModelsPreviewResult
const tab = (staged: Tab['staged']) => ({staged}) as Tab

describe('logical routes',()=>{
  it('does not substitute a same-name route for a staged route or an ambiguous default',()=>{
    expect(initialRoute(catalog,tab({}))).toBeUndefined()
    expect(initialRoute(catalog,tab({routeId:'missing',modelId:'m',provider:'p'}))).toBeUndefined()
    expect(initialRoute(catalog,tab({routeId:'r-two'}))).toBe(rows[1])
  })
  it('prefers an available daemon default only without a staged choice',()=>{
    expect(initialRoute({...catalog,defaultRoute:'r-two'},tab({}))).toBe(rows[1])
    expect(initialRoute({...catalog,defaultRoute:'r-two'},tab({routeId:'r-one'}))).toBe(rows[0])
    expect(initialRoute({...catalog,defaultRoute:'r-two',routes:[rows[0],{...rows[1],available:false}]},tab({}))).toBeUndefined()
  })
  it('keeps similarly named, fileless sessions distinct through parent grouping and tab matching',()=>{
    const sessions = ['a','b'].map((logicalId,i)=>({logicalId,file:'',name:'duplicate',parentLogicalId:i?'a':'',cwd:'/project'} as SessionSummary))
    const tabs = sessions.map(s=>({...s,session:'',id:'tab-'+s.logicalId}))
    const out = mergeRecents(tabs,threadRows(sessions,[]),[])
    expect(out.map(x=>[x.key,x.tab,x.row?.depth])).toEqual([['id:a','tab-a',0],['id:b','tab-b',1]])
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
