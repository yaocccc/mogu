import { vi } from 'vitest'
import { mount } from '@vue/test-utils'
import type { SessionInfo, SessionSummary } from '@/protocol/types'
import { bootTestPage } from './helpers'

export const sum = (file: string, over: Partial<SessionSummary> = {}): SessionSummary => ({
  file, nativeId: 'n' + file, indexName: '', nativeName: '', title: '', cwd: '/p', modified: 1, ...over,
})
export const live = (session: string, file: string, status: SessionInfo['status'], over: Partial<SessionInfo> = {}): SessionInfo => ({
  session,
  nativeId: '',
  file,
  indexName: '',
  nativeName: '',
  title: '',
  cwd: '/p',
  phase: 'live',
  status,
  modified: 0,
  ...over,
})

export async function boot(projects: unknown[] = [], over: Record<string, unknown> = {}, holdLive = false) {
  return bootTestPage(over, { projects, live: holdLive ? null : [] })
}

/** Mounts the sidebar attached to the page and lets its first list request go out. */
export async function mountSidebar() {
  const w = mount((await import('@/features/sidebar/Sidebar.vue')).default, { attachTo: document.body })
  await vi.advanceTimersByTimeAsync(200)
  return w
}

export function cleanupSidebar() {
  vi.useRealTimers()
  document.body.innerHTML = ''
}
