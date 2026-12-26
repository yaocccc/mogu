import { afterEach, expect, it } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { Methods } from '@/protocol/types'
import { bootTestPage, flush, items, meta, snapshot } from '../../../tests/helpers'
import { live } from '../../../tests/sidebar-helpers'

enableAutoUnmount(afterEach)

it('shows work below Home in Inbox and clears the unread count when the task opens', async () => {
  const run = live('h1', '/run', 'working', { logicalId: 'run', name: 'Build docs' })
  const env = await bootTestPage({}, { live: [run], projects: [{ name: 'Orchid', cwd: '/p' }] })
  const { installFeatures } = await import('@/features')
  installFeatures()
  const app = mount((await import('@/shell/AppShell.vue')).default, { attachTo: document.body })
  const working = { active: true, present: true, started: '', ended: '', turn: 1, input: 0, output: 0 }
  await env.reply(Methods.SessionSubscribe, snapshot('h1', 1, [], { ...run, busy: true, working }))

  const home = app.get('[data-testid="open-home"]')
  const inbox = app.find('button[data-testid="open-inbox"]')
  expect(inbox.exists()).toBe(true)
  expect(home.element.nextElementSibling).toBe(inbox.element)
  await inbox.trigger('click')
  expect(inbox.attributes('aria-current')).toBe('page')
  expect(home.attributes('aria-current')).toBeUndefined()
  expect(app.get('[data-testid="tab-title"]').text()).toBe('Inbox')
  expect(app.find('[data-testid="header-project"]').exists()).toBe(false)
  const task = () => app.get('[data-testid="inbox"]').get('button[data-testid="inbox-task"]')
  const count = () => app.find('[data-testid="inbox-count"]')
  expect(task().text()).toContain('Build docs')
  expect(task().attributes('data-kind')).toBe('working')
  expect(count().exists()).toBe(false)

  const search = app.get('[data-testid="inbox-search"]')
  await search.setValue('unrelated')
  expect(app.find('[data-testid="inbox-task"]').exists()).toBe(false)
  await search.setValue('ORCHID')
  expect(task().text()).toContain('Orchid')

  env.sock().event('session.patch', { session: 'h1', revision: 2,
    items: { start: 0, items: items('Built\n12 pages') },
    meta: meta('h1', { ...run, status: 'idle', working: { ...working, active: false } }) })
  await flush()
  expect(task().attributes('data-kind')).toBe('unread')
  expect(count().text()).toBe('1')
  expect(task().text()).toContain('Built 12 pages')

  await task().trigger('click')
  await flush()
  expect(env.sessions.activeTab.value?.logicalId).toBe('run')
  expect(app.get('[data-testid="tab-title"]').text()).toBe('Build docs')
  expect(count().exists()).toBe(false)
  await inbox.trigger('click')
  expect(app.get('[data-testid="inbox"]').text()).toContain('Inbox is empty')
  await home.trigger('click')
  expect(app.find('[data-testid="home"]').exists()).toBe(true)
  expect(inbox.attributes('aria-current')).toBeUndefined()
})
