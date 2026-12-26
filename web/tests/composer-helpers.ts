import { afterEach, beforeEach, expect, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import type { VueWrapper } from '@vue/test-utils'
import { Methods } from '@/protocol/types'
import type { ModelRoute, SessionMeta, SubmitParams } from '@/protocol/types'
import { flush, installTestPage, snapshot, startTestDaemon, trackRequests } from './helpers'

async function newPage(keepLocal = false) {
  if (keepLocal) sessionStorage.clear()
  const { connection, daemonStore, sessions: store, sock } = await installTestPage(keepLocal)
  const components = await import('./composer-page')
  components.installFeatures()
  return { connection, daemonStore, store, sock, ...components }
}

// A fresh page per test. Only an explicit reload can keep local preferences.
let initial: Awaited<ReturnType<typeof newPage>> | undefined
beforeEach(async () => { initial = await newPage() })

export async function setup(keepLocal = false, plugins?: string[]) {
  const page = initial && !keepLocal ? initial : await newPage(keepLocal)
  initial = undefined
  const { connection, sock, store } = page
  await startTestDaemon(connection, sock, plugins && { pluginCommands: plugins })
  await flush()
  const { pending, reply, fail } = trackRequests(sock)
  await reply(Methods.SessionsLive, { sessions: [] })
  await reply(Methods.ProjectsList, { projects: [] })
  if (!keepLocal) store.newDraft()
  return { ...page, reply, fail, pending }
}

export type Env = Awaited<ReturnType<typeof setup>>

export const firstRoute: ModelRoute = {
  routeId: 'r1', backendId: 'pi', backendName: 'Pi', provider: 'test', model: 'fixture-model',
  name: 'One', available: true, images: true, thinking: ['high', 'off', 'medium'],
}
export const secondRoute = { ...firstRoute, routeId: 'r2', model: 'fixture-second', name: 'Two' }
export const catalog = { routes: [firstRoute, secondRoute] }
export const routed = { logicalId: 'L', activeRoute: firstRoute.routeId }

export async function acceptSubmit(env: Env) {
  const params = env.pending(Methods.SessionSubmit)!.params as SubmitParams
  expect(params.operationId).toBeTruthy()
  await env.reply(Methods.SessionSubmit, { operationId: params.operationId, logicalId: routed.logicalId, state: 'accepted' })
  return params
}

export async function liveTab(env: Env, handle: string, over: Partial<SessionMeta> = {}) {
  const tab = env.store.openSession({ session: handle })!
  await env.reply(Methods.SessionSubscribe, snapshot(handle, 1, [], over))
  env.store.activate(tab.id)
  return env.store.getTab(tab.id)!
}

export const wrappers: VueWrapper[] = []
export function click(selector: string) {
  const el = document.querySelector(selector) as HTMLElement | null
  if (!el) throw new Error('missing ' + selector)
  el.click()
}
export function slider() {
  return document.querySelector<HTMLInputElement>('[data-testid="thinking-levels"] input[type="range"]')!
}
export function slide(index: number, commit = true) {
  const input = slider()
  input.focus()
  input.value = String(index)
  input.dispatchEvent(new Event('input', { bubbles: true }))
  if (commit) input.dispatchEvent(new Event('change', { bubbles: true }))
}
export function mountComposer(env: Env, tab: unknown) {
  const w = mount(env.Composer, { props: { tab: tab as never }, attachTo: document.body })
  wrappers.push(w)
  return w
}
afterEach(() => {
  while (wrappers.length) wrappers.pop()!.unmount()
  vi.useRealTimers()
})

export async function type(w: VueWrapper, text: string) {
  const ta = w.get('textarea')
  await ta.setValue(text)
  const el = ta.element as HTMLTextAreaElement
  el.setSelectionRange(text.length, text.length)
  await ta.trigger('keyup')
  await flush()
}
