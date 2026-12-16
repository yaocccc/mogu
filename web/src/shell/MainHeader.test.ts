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
    activeTab: ref({ id: 't', cwd: '/p', phase: 'ready' }),
    resubscribe: vi.fn(),
    tabMeta: () => undefined,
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
afterEach(() => { while (wrappers.length) wrappers.pop()!.unmount() })

async function header() {
  const { ui } = await import('@/stores/ui')
  const Header = (await import('./MainHeader.vue')).default
  const w = mount(Header, { global: { stubs: { HeaderMenu: { template: '<div><slot /></div>' }, Region: true } } })
  wrappers.push(w)
  return { w, ui }
}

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
