import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import type { VueWrapper } from '@vue/test-utils'

const h = vi.hoisted(() => ({ narrow: { value: true }, chat: 'a', current: 'b' }))

vi.mock('@/lib/media', async (importOriginal) => {
  const { ref } = await import('vue')
  const narrow = ref(true)
  h.narrow = narrow
  return { ...(await importOriginal<object>()), narrow }
})
vi.mock('@/stores/sessions', async () => {
  const { ref } = await import('vue')
  return {
    activeTab: ref({ id: 't', cwd: '/checkout/topic', projectCwd: '/p', phase: 'ready' }),
    tabProjectCwd: (tab: { projectCwd: string }) => tab.projectCwd,
    isDraft: () => false,
    resubscribe: vi.fn(),
    tabTitle: () => 'Same title',
  }
})
vi.mock('@/stores/daemons', async () => {
  const { reactive } = await import('vue')
  const daemons = reactive({ current: 'b' })
  const profiles: Record<string, { id: string; name: string }> = { a: { id: 'a', name: 'alpha-box' }, b: { id: 'b', name: 'beta-box' } }
  return {
    daemons,
    chatId: () => h.chat,
    currentProfile: () => profiles[daemons.current],
    profileById: (id: string) => profiles[id],
    profileLabel: (p: { name: string }) => p.name,
  }
})

const wrappers: VueWrapper[] = []
afterEach(() => {
  while (wrappers.length) wrappers.pop()!.unmount()
  h.narrow.value = true
})

async function header() {
  const { ui } = await import('@/stores/ui')
  const Header = (await import('./MainHeader.vue')).default
  const w = mount(Header, { global: { stubs: { HeaderMenu: { template: '<div><slot /></div>' }, HeaderStatus: true } } })
  wrappers.push(w)
  return { w, ui }
}

it.each([false, true])('shows the owning project after the title and keeps the checkout on hover (narrow: %s)', async narrow => {
  const { daemon } = await import('@/stores/daemon')
  const previous = daemon.projects
  try {
    daemon.projects = [{ cwd: '/p', name: 'Design Tools' }]
    h.chat = 'a'
    const { w, ui } = await header()
    h.narrow.value = narrow
    ui.drawerOpen = false
    await w.vm.$nextTick()
    const project = w.get('[data-testid="tab-title"] + [data-testid="header-project"]')
    expect(project.text()).toBe('Design Tools')
    expect(project.attributes('title')).toBe('/checkout/topic')
    expect(w.get('h1').text()).not.toContain('/checkout/topic')
    expect(w.find('[data-testid="header-cwd"]').exists()).toBe(false)
  } finally {
    daemon.projects = previous
  }
})

it('keeps the sidebar toggle in the header on desktop and mobile', async () => {
  const { w, ui } = await header()
  h.narrow.value = false
  ui.sidebarHidden = false
  await w.vm.$nextTick()
  expect(w.get('[data-testid="hide-sidebar"]').attributes('aria-pressed')).toBe('true')
  ui.sidebarHidden = true
  await w.vm.$nextTick()
  expect(w.get('[data-testid="show-sidebar"]').attributes('aria-pressed')).toBe('false')
  ui.sidebarHidden = false
  h.narrow.value = true
  ui.drawerOpen = true
  await w.vm.$nextTick()
  expect(w.get('[data-testid="hide-sidebar"]').attributes('aria-pressed')).toBe('true')
  ui.drawerOpen = false
  await w.vm.$nextTick()
  expect(w.get('[data-testid="show-sidebar"]').attributes('aria-pressed')).toBe('false')
})

describe('MainHeader host tag', () => {
  it('names another daemon only on a narrow window with the drawer closed', async () => {
    const { w, ui } = await header()
    ui.drawerOpen = false
    h.chat = 'a'
    await w.vm.$nextTick()
    const tag = w.get('[data-testid="header-host"]')
    expect(tag.text()).toBe('alpha-box')
    expect(tag.attributes('title')).toContain('workspace on beta-box')
    // The title stays the accessible name; the tag does not join it.
    expect(w.get('h1').attributes('aria-label')).toBe('Same title')

    ui.drawerOpen = true // the drawer already names the host
    await w.vm.$nextTick()
    expect(w.find('[data-testid="header-host"]').exists()).toBe(false)
    ui.drawerOpen = false
    h.narrow.value = false
    await w.vm.$nextTick()
    expect(w.find('[data-testid="header-host"]').exists()).toBe(false)
  })

  it('stays hidden for the workspace daemon', async () => {
    h.narrow.value = true
    h.chat = 'b'
    const { w, ui } = await header()
    ui.drawerOpen = false
    await w.vm.$nextTick()
    expect(w.find('[data-testid="header-host"]').exists()).toBe(false)
  })
})
