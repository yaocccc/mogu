import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import * as i18n from '@/lib/i18n'
import { boot } from '../../../tests/sidebar-helpers'
import { GAUGE_WIDTH, barFillPercent } from './history'
import PluginFooter from './PluginFooter.vue'

afterEach(() => {
  vi.useRealTimers()
  document.body.innerHTML = ''
})

describe('sidebar footer', () => {
  it('renders icon-above-percentage footer meters and opens the structured detail popover on tap', async () => {
    const env = await boot([{ name: 'P', cwd: '/home/u/proj' }], {})
    // No plugin contribution, no meters. The client never subscribes to raw usage.
    expect(env.sock().sent.some((f) => f.method === 'usage.plans')).toBe(false)
    const w = mount(PluginFooter, { attachTo: document.body })
    await nextTick()
    expect(w.find('[data-testid="plugin-footer"]').exists()).toBe(false)
    // Custom plugin meters follow supplied tones strictly, whatever the percentage.
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'Plan usage', titleZh: '套餐用量', meters: [
      { label: 'Codex', short: 'Cx', percent: 8, tone: 'danger', resetAt: env.daemonStore.daemonNow() + 3 * 3_600_000 },
      { label: 'Opus', short: 'Op', percent: 20, tone: 'warning' },
      { label: 'Fable', percent: 60 },
      { label: 'Empty', short: 'Em', percent: 0, tone: 'danger' },
      { label: 'Calm', short: 'Ca', percent: 5 },
      { label: 'Idle', percent: 0 },
    ] } })
    await nextTick()
    const meters = w.findAll('[data-testid="plugin-meter"]')
    expect(meters.map((r) => r.attributes('data-tone'))).toEqual(['danger', 'warning', 'ok', 'danger', 'ok', 'ok'])
    expect(meters.every((r) => r.attributes('data-style') === 'gauge')).toBe(true)
    const value = (i: number) => meters[i].find('[data-testid="plugin-meter-value"]')
    expect(value(0).text()).toBe('8%')
    expect(value(0).classes()).toContain('text-danger')
    expect(value(1).text()).toBe('20%')
    expect(value(1).classes()).toContain('text-warning')
    expect(value(2).text()).toBe('60%')
    expect(value(2).classes()).toContain('text-muted')
    expect(w.html()).not.toContain('bg-accent')
    expect(value(3).text()).toBe('0%')
    expect(value(3).classes()).toContain('text-danger')
    expect(value(4).text()).toBe('5%')
    expect(value(4).classes()).toContain('text-muted')
    expect(value(5).text()).toBe('0%')
    expect(value(5).classes()).toContain('text-muted')
    expect(w.find('button').attributes('aria-label')).toContain('Codex 8%')

    await w.find('button').trigger('click')
    await nextTick()
    // The detail is a Popover teleported to <body>.
    const detail = () => document.querySelector('[data-testid="plugin-footer-detail"]')!
    expect(detail().textContent).toMatch(/Plan usage|套餐用量/)
    expect(detail().textContent).toContain('Codex')
    expect(detail().textContent).toContain('8%')
    expect(detail().textContent).toMatch(/Resets in (?:3h|2h 59m)|(?:3h|2h 59m) 后重置/)
    expect(detail().querySelector('.bg-danger')).not.toBeNull()
    // Only the meter with a reset time carries a reset countdown tooltip.
    expect(detail().querySelectorAll('[title^="Resets in"], [title$="后重置"]')).toHaveLength(1)
    // A hot update replaces the meters and the title.
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'Budget', meters: [{ label: 'Team', percent: 42 }] } })
    await nextTick()
    expect(w.findAll('[data-testid="plugin-meter"]')).toHaveLength(1)
    expect(w.find('[data-testid="plugin-meter-value"]').text()).toBe('42%')
    expect(detail().textContent).toContain('Budget')
    expect(detail().textContent).toContain('42%')
    // The browsed daemon's footer, not the chat daemon's.
    env.workspace.pinned.value = { ...env.workspace.browsing.value, url: 'ws://other/ws', hasDraft: false, info: { ...env.daemonStore.daemon.info!, pluginFooter: { title: 'O', meters: [{ label: 'Other', short: 'Ot', percent: 10 }] } } }
    await nextTick()
    expect(w.find('[data-testid="plugin-meter-value"]').text()).toBe('10%')
    expect(w.find('button').attributes('aria-label')).toContain('Other 10%')
    env.workspace.pinned.value = null
    await nextTick()
    // Unloading (no footer in the replacement) hides the block.
    env.sock().event('plugins.sidebarChanged', { items: [] })
    await nextTick()
    expect(w.find('[data-testid="plugin-footer"]').exists()).toBe(false)
    w.unmount()
  })

  it('keeps minimal meters compact and supports delayed hover, pin, keyboard, and disabled details', async () => {
    const env = await boot([], {})
    const w = mount(PluginFooter, { props: { max: 0 }, attachTo: document.body })
    vi.useFakeTimers()
    const publish = (popover?: string) => env.sock().event('plugins.sidebarChanged', { items: [], footer: {
      variant: 'minimal', title: 'Build', popover,
      meters: [{ label: 'First', percent: 24.6 }, { label: 'Second', percent: 60 }, { label: 'Third', percent: 70 }],
      details: [{ label: 'Cost', value: '<b>', spans: [{ text: '<b>', code: true, tone: 'success' }] }],
    } })
    const detail = () => document.querySelector<HTMLElement>('[data-testid="plugin-footer-detail"]')
    try {
      publish()
      await nextTick()
      const root = w.get('[data-testid="plugin-footer"]')
      const trigger = w.get<HTMLButtonElement>('button')
      expect(root.get('[data-testid="plugin-meter"]').text()).toBe('25%')
      expect(root.get('[data-testid="plugin-meter-more"]').text()).toBe('+2')
      await root.trigger('mouseenter')
      await vi.advanceTimersByTimeAsync(199)
      expect(detail()).toBeNull()
      await vi.advanceTimersByTimeAsync(1)
      expect(detail()!.querySelectorAll('.bg-meter-track')).toHaveLength(3)
      expect(detail()!.querySelector('code.text-success')!.textContent).toBe('<b>')
      expect(detail()!.querySelector('b')).toBeNull()
      await root.trigger('mouseleave')
      detail()!.dispatchEvent(new MouseEvent('mouseenter'))
      await vi.advanceTimersByTimeAsync(300)
      expect(detail()).not.toBeNull()
      detail()!.dispatchEvent(new MouseEvent('mouseleave'))
      await vi.advanceTimersByTimeAsync(300)
      expect(detail()).toBeNull()
      await root.trigger('mouseenter')
      await vi.advanceTimersByTimeAsync(200)
      await trigger.trigger('click', { detail: 1 })
      await root.trigger('mouseleave')
      await vi.advanceTimersByTimeAsync(300)
      expect(detail()).not.toBeNull()
      document.body.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
      await nextTick()
      expect(detail()).toBeNull()
      trigger.element.focus()
      await trigger.trigger('click', { detail: 0 })
      await nextTick()
      expect(document.activeElement).toBe(detail())
      expect(trigger.attributes('aria-controls')).toBe(detail()!.id)
      expect(detail()!.classList.contains('overflow-y-auto')).toBe(true)
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
      await nextTick()
      expect(document.activeElement).toBe(trigger.element)
      expect(trigger.attributes('aria-expanded')).toBe('false')
      await root.trigger('mouseenter')
      publish('click')
      await vi.advanceTimersByTimeAsync(300)
      expect(detail()).toBeNull()
      await root.trigger('mouseenter')
      await vi.advanceTimersByTimeAsync(300)
      expect(detail()).toBeNull()
      await trigger.trigger('click', { detail: 1 })
      expect(detail()).not.toBeNull()
      publish('none')
      await nextTick()
      expect(w.find('button').exists()).toBe(false)
      expect(detail()).toBeNull()
      expect(w.text()).toContain('25%')
    } finally {
      w.unmount()
    }
  })

  it('shows plugin footer details only in the hover detail, one row each', async () => {
    const env = await boot([{ name: 'P', cwd: '/home/u/proj' }], {})
    const w = mount(PluginFooter, { attachTo: document.body })
    const reset = env.daemonStore.daemonNow() + 2 * 3_600_000
    // Meters plus details: the footer bars are the meters only.
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'Plan usage', meters: [
      { label: 'Codex 7d', short: '7d', percent: 40 },
    ], details: [
      { label: 'Codex 5h', value: '12%', tone: 'warning', resetAt: reset },
      { label: 'Codex credits', value: '0' },
      { label: '\x1b[31mEvil\nrow', value: 'unlimited' },
      { label: '', value: 'dropped' },
    ] } })
    await nextTick()
    expect(w.findAll('[data-testid="plugin-meter"]')).toHaveLength(1)
    expect(w.find('[data-testid="plugin-footer-details-entry"]').exists()).toBe(false)
    expect(w.text()).not.toContain('12%')
    expect(w.find('button').attributes('aria-label')).toContain('Codex 5h 12%')
    await w.find('button').trigger('click')
    await nextTick()
    const detail = () => document.querySelector('[data-testid="plugin-footer-detail"]')!
    const rows = () => Array.from(detail().querySelectorAll('[data-testid="plugin-footer-detail-row"]'))
    expect(rows()).toHaveLength(3)
    expect(rows()[0].textContent).toContain('Codex')
    expect(rows()[0].textContent).toContain('5h')
    expect(rows()[0].textContent).toContain('12%')
    expect(rows()[0].textContent).toMatch(/Resets in (?:2h|1h 59m)|(?:2h|1h 59m) 后重置/)
    expect(rows()[1].textContent).toContain('Codex credits')
    expect(rows()[1].textContent).toContain('0')
    expect(rows()[2].textContent).toContain('Evil row')
    expect(rows()[2].textContent).toContain('unlimited')
    expect(rows()[0].querySelector('[title^="Resets in"], [title$="后重置"]')).not.toBeNull()
    expect(rows()[1].querySelector('[title^="Resets in"], [title$="后重置"]')).toBeNull()
    expect(rows()[0].getAttribute('data-tone')).toBe('warning')
    expect(rows()[0].querySelector('.text-warning')).not.toBeNull()
    // Percentage detail rows share the bar layout; balance/text details have no bar.
    expect(detail().querySelectorAll('.bg-meter-track')).toHaveLength(2)
    expect(detail().innerHTML).not.toContain('\x1b')

    // Details only: a neutral gauge icon entry, no percentage, no bar.
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'Plan usage', meters: [], details: [{ label: 'Codex credits', value: '3000' }] } })
    await nextTick()
    expect(w.find('[data-testid="plugin-footer"]').exists()).toBe(true)
    expect(w.findAll('[data-testid="plugin-meter"]')).toHaveLength(0)
    expect(w.find('[data-testid="plugin-footer-details-entry"] svg').exists()).toBe(true)
    expect(w.find('button').text()).not.toMatch(/%|3,000/)
    expect(rows()).toHaveLength(1)
    expect(rows()[0].textContent).toContain('Codex credits')
    expect(rows()[0].textContent).toContain('3,000')
    expect(detail().querySelectorAll('.bg-meter-track')).toHaveLength(0)
    // Nothing at all hides the block; details never subscribe to raw usage.
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'Plan usage', meters: [], details: [] } })
    await nextTick()
    expect(w.find('[data-testid="plugin-footer"]').exists()).toBe(false)
    expect(env.sock().sent.some((f) => f.method === 'usage.plans')).toBe(false)
    w.unmount()
  })

  it('clamps the remaining share for vertical quota bars', () => {
    expect(barFillPercent(100)).toBe(100)
    expect(barFillPercent(25)).toBe(25)
    expect(barFillPercent(0)).toBe(0)
    expect(barFillPercent(140)).toBe(100)
    expect(barFillPercent(-5)).toBe(0)
    expect(barFillPercent(Number.NaN)).toBe(0)
  })

  it('uses horizontal inline layout for <3 meters and stacked layout for 3+ meters with +N overflow', async () => {
    const env = await boot([{ name: 'P', cwd: '/home/u/proj' }])
    env.daemonStore.daemon.info = { ...env.daemonStore.daemon.info!, pluginFooter: { title: 'QUOTA', meters: [
      { label: 'Codex', logo: 'hex-knot', percent: 62 },
      { label: 'Claude', logo: 'starburst', percent: 12 },
    ] } }
    const w = mount(PluginFooter, { attachTo: document.body })
    await nextTick()
    const pair = w.findAll('[data-testid="plugin-meter"]')
    expect(pair).toHaveLength(2)
    expect(pair.map((el) => el.attributes('data-style'))).toEqual(['inline', 'inline'])
    expect(pair.every((el) => el.classes().includes('flex-row'))).toBe(true)
    expect(pair.map((el) => el.find('[data-testid="plugin-meter-value"]').text())).toEqual(['62%', '12%'])
    w.unmount()

    env.daemonStore.daemon.info = { ...env.daemonStore.daemon.info!, pluginFooter: { title: 'Plan usage', meters: [
      { label: 'Codex', short: 'Cx', percent: 50 },
      { label: 'Claude', short: 'Cl', percent: 40 },
      { label: 'Opus', short: 'Op', percent: 30 },
    ] } }
    const w2 = mount(PluginFooter, { attachTo: document.body, props: { max: 1 } })
    await nextTick()
    const items = w2.findAll('[data-testid="plugin-meter"]')
    expect(items).toHaveLength(1)
    expect(items[0].attributes('data-style')).toBe('gauge')
    expect(items[0].classes()).toContain('flex-col')
    expect(items[0].attributes('style')).toContain(`min-width: ${GAUGE_WIDTH}px`)
    expect(items[0].find('[data-testid="plugin-meter-value"]').text()).toBe('50%')
    expect(w2.find('[data-testid="plugin-meter-more"]').text()).toBe('+2')
    expect(w2.find('button').text().replace(/\s+/g, '')).toBe('50%+2')
    await w2.find('button').trigger('click')
    await nextTick()
    const detail = document.querySelector('[data-testid="plugin-footer-detail"]')!
    for (const l of ['Codex', 'Claude', 'Opus']) expect(detail.textContent).toContain(l)
    w2.unmount()
  })

  it('folds overflow into +N, keeps 0% track empty, and renders balance-only quota entry', async () => {
    const env = await boot([{ name: 'P', cwd: '/home/u/proj' }])
    i18n.language.value = 'en'
    const now = env.daemonStore.daemonNow()
    env.daemonStore.daemon.info = { ...env.daemonStore.daemon.info!, pluginFooter: {
      title: 'QUOTA',
      meters: [
        { label: 'pi · Codex', percent: 0, tone: 'danger', resetAt: now + (24 + 8) * 3_600_000 },
        { label: 'agy · Gemini Pro', percent: 14, tone: 'warning', resetAt: now + 2 * 3_600_000 },
        { label: 'agy · Gemini 7d', percent: 93, resetAt: now + (3 * 24 + 13) * 3_600_000 },
        ...Array.from({ length: 10 }, (_, i) => ({ label: `pool-${i + 4}`, percent: 50 + i })),
      ],
      details: [
        { label: 'codex · Codex 5h', value: '14%', tone: 'warning', resetAt: now + 2 * 3_600_000 },
        { label: 'pi · Codex credits', value: '36.5k' },
      ],
    } }
    const w = mount(PluginFooter, { attachTo: document.body, props: { max: 3 } })
    await nextTick()
    expect(w.findAll('[data-testid="plugin-meter"]')).toHaveLength(3)
    expect(w.get('[data-testid="plugin-meter-more"]').text()).toBe('+10')
    expect(w.findAll('[data-testid="plugin-meter-value"]')[0].text()).toBe('0%')
    await w.get('button').trigger('click')
    await nextTick()
    const detail = document.querySelector('[data-testid="plugin-footer-detail"]')!
    expect(detail.getAttribute('aria-label')).toBe('Remaining quota')
    const meterRows = detail.querySelectorAll('[data-testid="plugin-footer-meter-row"]')
    const detailRows = detail.querySelectorAll('[data-testid="plugin-footer-detail-row"]')
    expect(meterRows).toHaveLength(13)
    expect(detailRows).toHaveLength(2)
    expect(meterRows[0].querySelector('.bg-meter-track > span')).toBeNull()
    expect(detailRows[0].querySelector('.bg-meter-track > span')).not.toBeNull()
    expect(detailRows[1].querySelector('.bg-meter-track')).toBeNull()
    expect(detail.querySelectorAll('.bg-meter-track')).toHaveLength(14)
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    expect(document.querySelector('[data-testid="plugin-footer-detail"]')).toBeNull()

    // Balance-only quota entry uses QUOTA: Credits 42 aria-label without meters.
    env.sock().event('plugins.sidebarChanged', {
      items: [],
      footer: { title: 'QUOTA', meters: [], details: [{ label: 'Credits', value: '42' }] },
    })
    await nextTick()
    expect(w.find('[data-testid="plugin-footer-details-entry"]').exists()).toBe(true)
    expect(w.findAll('[data-testid="plugin-meter"]')).toHaveLength(0)
    expect(w.get('button').attributes('aria-label')).toBe('QUOTA: Credits 42')
    await w.get('button').trigger('click')
    await nextTick()
    const balance = document.querySelector('[data-testid="plugin-footer-detail"]')!
    expect(balance.querySelector('[data-testid="plugin-footer-detail-row"]')?.textContent).toMatch(/Credits[\s\S]*42/)
    w.unmount()
  })
})
