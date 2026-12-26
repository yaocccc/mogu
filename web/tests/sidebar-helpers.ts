import { vi } from 'vitest'
import { mount } from '@vue/test-utils'
import type { SessionInfo, SessionSummary } from '@/protocol/types'
import { bootTestPage } from './helpers'
import ResumeDialog from '@/features/sidebar/ResumeDialog.vue'
import Sidebar from '@/features/sidebar/Sidebar.vue'

export const sum = (file: string, over: Partial<SessionSummary> = {}): SessionSummary => ({ file, nativeId: 'n' + file, cwd: '/p', modified: 1, ...over })
export const live = (session: string, file: string, status: SessionInfo['status'], over: Partial<SessionInfo> = {}): SessionInfo => ({
  session,
  nativeId: '',
  file,
  name: '',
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

/** Boots a logical-sessions daemon and opens the resume dialog for /p. */
export async function bootResume() {
  const env = await boot([], {})
  return { ...env, picker: mount(ResumeDialog, { props: { cwd: '/p' } }) }
}

/** Mounts the sidebar attached to the page and lets its first list request go out. */
export async function mountSidebar() {
  const w = mount(Sidebar, { attachTo: document.body })
  await vi.advanceTimersByTimeAsync(200)
  return w
}
