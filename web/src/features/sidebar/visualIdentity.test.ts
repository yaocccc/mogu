import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { reactive, shallowReactive } from 'vue'
import { Methods } from '@/protocol/types'
import { bootTestPage } from '../../../tests/helpers'

afterEach(() => {
  vi.useRealTimers()
  document.body.innerHTML = ''
})

describe('unified backend visual identity (web)', () => {
  it('renders genuine SVG brand logos for session ownership, multi-instance tooltips, and vertical quota bars', async () => {
    vi.useFakeTimers()
    const env = await bootTestPage(
      {
        backends: {
          pi: { name: 'Pi', short: 'π', logo: 'block-monogram' },
          'codex-work': { name: 'Codex Work', short: 'C1', logo: 'hex-knot' },
          'codex-home': { name: 'Codex Home', short: 'C2', logo: 'hex-knot' },
          agy: { name: 'Antigravity CLI', short: '△', logo: 'rising-arch' },
        },
        pluginFooter: {
          title: 'QUOTA',
          meters: [
            { label: 'codex-work · Codex 7d', short: 'C1', logo: 'hex-knot', percent: 0, tone: 'danger', resetAt: Date.now() + 3600_000 },
            { label: 'Gemini Models 7d', short: '✦', logo: 'four-spark', percent: 94, resetAt: Date.now() + 72 * 3600_000 },
            { label: 'Claude', short: '✳', logo: 'starburst', percent: 18, tone: 'warning' },
          ],
          details: [
            { label: 'Gemini Models 5h', value: '85%', resetAt: Date.now() + 90 * 60_000 },
          ],
        },
      } as Record<string, unknown>,
      {
        projects: [{ name: 'mogu', cwd: '/p' }],
        live: [
          {
            session: 's1', logicalId: 'l1', source: 'codex-work', nativeId: 'n1',
            file: '', name: 'Fix Web rendering', title: 'Fix Web rendering',
            cwd: '/p', phase: 'live', status: 'working', modified: 100,
          },
          {
            session: 's2', logicalId: 'l2', source: 'codex-home', nativeId: 'n2',
            file: '', name: 'Personal prototype', title: 'Personal prototype',
            cwd: '/p', phase: 'live', status: 'waiting', modified: 95,
          },
          // Unpublished running session exposes backendId without source.
          {
            session: 's3', nativeId: '', backendId: 'agy',
            file: '', name: 'Fresh agy turn', title: 'Fresh agy turn',
            cwd: '/p', phase: 'starting', status: 'working', modified: 90,
          },
        ],
      },
    )

    const { openSession } = await import('@/stores/sessions')
    const { narrow } = await import('@/lib/media')

    // Pi session using an Anthropic/Claude model must still show Pi's logo (ownership, not model provider).
    const piTab = openSession({ logicalId: 'l-pi', source: 'pi', file: '/p/pi.jsonl', cwd: '/p' })!
    piTab.phase = 'ready'
    piTab.snapshot = {
      revision: 1,
      items: [],
      meta: {
        session: 's-pi', logicalId: 'l-pi', source: 'pi', nativeId: 'n-pi',
        file: '/p/pi.jsonl', name: 'Pi on Claude', title: 'Pi on Claude',
        cwd: '/p', phase: 'live', status: 'idle', modified: 120,
        busy: false, compacting: false,
        model: { id: 'claude-sonnet-4', name: 'Claude Sonnet 4', provider: 'anthropic' },
        thinking: '', stats: {} as never, working: {} as never, messageCount: 2,
      },
    }

    const w = mount((await import('./Sidebar.vue')).default, { attachTo: document.body })
    await vi.advanceTimersByTimeAsync(200)
    await env.reply(Methods.SessionsList, {
      sessions: [
        { logicalId: 'r1', source: 'pi', nativeId: 'rn1', file: '/p/pi.jsonl', name: 'Pi session', cwd: '/p', modified: 90 },
        { logicalId: 'r2', source: 'agy', nativeId: 'rn2', file: '', name: 'Agy session', cwd: '/p', modified: 80 },
        { logicalId: 'r3', source: 'missing-old', nativeId: 'rn3', file: '', name: 'Legacy session', cwd: '/p', modified: 70 },
      ],
    })

    // Active rows render genuine <svg><path> logos matching owning backend (not model provider).
    const activeRows = w.findAll('[data-testid="active-row"]')
    const activeByTitle = new Map(activeRows.map(r => [r.find('[data-testid="active-title"]').text(), r]))
    expect(activeByTitle.get('Pi on Claude')!.find('[data-testid="brand-icon"]').attributes('data-logo')).toBe('block-monogram')
    expect(activeByTitle.get('Pi on Claude')!.find('[data-testid="brand-icon"] path').exists()).toBe(true)
    expect(activeByTitle.get('Pi on Claude')!.find('[data-testid="brand-icon"] text').exists()).toBe(false)

    // Multiple instances sharing OpenAI logo distinguish themselves via brand tooltip.
    expect(activeByTitle.get('Fix Web rendering')!.find('[data-testid="brand-icon"]').attributes('data-logo')).toBe('hex-knot')
    expect(activeByTitle.get('Fix Web rendering')!.find('[data-testid="session-brand"]').attributes('title')).toBe('Codex Work (C1)')
    expect(activeByTitle.get('Personal prototype')!.find('[data-testid="brand-icon"]').attributes('data-logo')).toBe('hex-knot')
    expect(activeByTitle.get('Personal prototype')!.find('[data-testid="session-brand"]').attributes('title')).toBe('Codex Home (C2)')
    // Existing status indicators stay intact alongside logos.
    expect(activeByTitle.get('Fix Web rendering')!.find('[data-testid="active-spinner"]').exists()).toBe(true)
    expect(activeByTitle.get('Personal prototype')!.find('[data-testid="waiting-mark"]').exists()).toBe(true)
    // Unpublished running session resolves ownership via backendId.
    expect(activeByTitle.get('Fresh agy turn')!.find('[data-testid="brand-icon"]').attributes('data-logo')).toBe('rising-arch')
    // Identity never leaks into title text or close button aria-label.
    expect(activeByTitle.get('Fix Web rendering')!.find('[data-testid="active-title"]').text()).toBe('Fix Web rendering')
    expect(activeByTitle.get('Fix Web rendering')!.find('[data-testid="active-close"]').attributes('aria-label')).toContain('Fix Web rendering')
    expect(activeByTitle.get('Fix Web rendering')!.find('[data-testid="active-close"]').attributes('aria-label')).not.toContain('C1')

    // Recent rows: known backends render SVG logos; unknown ownership omits logo (no guessed logo).
    const recentRows = w.findAll('[data-testid="history-row"]')
    expect(recentRows[0].find('[data-testid="brand-icon"]').attributes('data-logo')).toBe('block-monogram')
    expect(recentRows[1].find('[data-testid="brand-icon"]').attributes('data-logo')).toBe('rising-arch')
    expect(recentRows[2].find('[data-testid="brand-icon"]').exists()).toBe(false)

    // Quota footer renders neutral 16px SVG brand marks above 12px percentages using built-in quota tones (0% danger, <15% warning, >=15% ok).
    const meters = w.findAll('[data-testid="plugin-meter"]')
    expect(meters).toHaveLength(3)
    expect(meters.map(m => m.attributes('data-style'))).toEqual(['gauge', 'gauge', 'gauge'])
    expect(meters.map(m => m.find('[data-testid="plugin-meter-logo"]').attributes('data-logo'))).toEqual(['hex-knot', 'four-spark', 'starburst'])
    expect(meters.every(m => {
      const classes = m.find('[data-testid="plugin-meter-logo"]').classes()
      return classes.includes('text-muted') && !classes.includes('text-danger') && !classes.includes('text-warning')
    })).toBe(true)
    expect(meters.map(m => m.attributes('data-tone'))).toEqual(['danger', 'ok', 'ok'])
    expect(meters.map(m => m.find('[data-testid="plugin-meter-value"]').text())).toEqual(['0%', '94%', '18%'])
    expect(meters[0].find('[data-testid="plugin-meter-value"]').classes()).toContain('text-danger')
    expect(meters[2].find('[data-testid="plugin-meter-value"]').classes()).toContain('text-muted')

    // Hover/click popover opens with neutral SVG brand marks, parsed model name + cycle + backend tag, 4px bars, percentages, and reset text.
    await w.find('[data-testid="plugin-footer"] button').trigger('click')
    const detail = document.body.querySelector('[data-testid="plugin-footer-detail"]')!
    expect(detail).toBeTruthy()
    expect(detail.querySelector('h3')!.textContent).toMatch(/Remaining quota|剩余额度/)
    expect(detail.textContent).toContain('Codex')
    expect(detail.textContent).toContain('codex-work')
    expect(detail.textContent).toContain('Gemini Models')
    expect(detail.querySelectorAll('[data-testid="quota-backend-tag"]')[0]?.textContent).toBe('codex-work')
    expect(Array.from(detail.querySelectorAll('[data-testid="quota-window"]')).map(e => e.textContent)).toEqual(['7d', '7d', '5h'])
    const popoverLogos = Array.from(detail.querySelectorAll('[data-testid="brand-icon"]'))
    expect(popoverLogos).toHaveLength(4) // 3 weekly meters + matched 5h Gemini Models detail
    expect(popoverLogos.every(el => {
      const cls = el.parentElement?.className ?? ''
      return cls.includes('text-muted') && !cls.includes('text-danger') && !cls.includes('text-warning')
    })).toBe(true)
    expect(detail.querySelectorAll('.bg-meter-track')).toHaveLength(4) // 3 meters + 1 percentage detail

    // Narrow/mobile layout preserves brand icons and sidebar rows.
    narrow.value = true
    await vi.advanceTimersByTimeAsync(50)
    expect(w.findAll('[data-testid="active-row"] [data-testid="brand-icon"]').length).toBeGreaterThanOrEqual(4)

    w.unmount()
  })

  it('scopes backend metadata strictly per daemon when remote hosts reuse backend IDs', async () => {
    vi.useFakeTimers()
    const env = await bootTestPage(
      {
        hostname: 'local-box',
        backends: {
          shared: { name: 'Local Pi', short: 'π', logo: 'block-monogram' },
        },
      } as Record<string, unknown>,
      {
        projects: [{ name: 'mogu', cwd: '/p' }],
        live: [
          {
            session: 's-local', logicalId: 'l-local', source: 'shared', nativeId: 'n1',
            file: '', name: 'Local shared task', title: 'Local shared task',
            cwd: '/p', phase: 'live', status: 'working', modified: 100,
          },
        ],
      },
    )

    const { activeHosts } = await import('@/stores/active')
    const { ActiveCache } = await import('@/stores/activeCache')
    const { daemon } = await import('@/stores/daemon')
    const { chatId } = await import('@/stores/daemons')

    // Seed activeHosts with both foreground and a remote daemon that defines "shared" as Antigravity.
    const remoteList = shallowReactive({
      cache: new ActiveCache('ws://10.0.0.8:8765/ws'),
      info: {
        ...daemon.info!,
        hostname: 'remote-box',
        backends: {
          shared: { name: 'Remote Agy', short: 'R2', logo: 'rising-arch' },
        },
      },
      projects: [{ name: 'app', cwd: '/remote/app' }],
      rows: [{
        logicalId: 'r-remote', source: 'shared', session: 's-r', file: '',
        cwd: '/remote/app', title: 'Remote shared task', status: 'working' as const, unread: false,
      }],
      viewed: '',
      dismissed: new Map(),
    })
    activeHosts.set(chatId(), reactive({ url: 'ws://localhost:8765/ws', status: 'online' as const, working: 1, waiting: 0 }))
    activeHosts.set('remote', reactive({ url: 'ws://10.0.0.8:8765/ws', list: remoteList, status: 'online' as const, working: 1, waiting: 0 }))

    const w = mount((await import('./Sidebar.vue')).default, { attachTo: document.body })
    await vi.advanceTimersByTimeAsync(200)
    await env.reply(Methods.SessionsList, { sessions: [] })

    const activeRows = w.findAll('[data-testid="active-row"]')
    const byTitle = new Map(activeRows.map(r => [r.find('[data-testid="active-title"]').text(), r]))
    expect(byTitle.get('Local shared task')!.find('[data-testid="brand-icon"]').attributes('data-logo')).toBe('block-monogram')
    expect(byTitle.get('Remote shared task')!.find('[data-testid="brand-icon"]').attributes('data-logo')).toBe('rising-arch')
    expect(byTitle.get('Remote shared task')!.find('[data-testid="session-brand"]').attributes('title')).toBe('Remote Agy (R2)')

    w.unmount()
  })

  it('ignores untrusted logo refs safely in footer gauges and preserves minimal mode', async () => {
    vi.useFakeTimers()
    await bootTestPage({
      pluginFooter: {
        title: 'METRICS',
        meters: [
          { label: 'Valid Logo', short: 'X1', logo: 'hex-knot', percent: 80 },
          { label: 'Missing Logo Explicit Short', short: 'CI', percent: 50 },
          { label: 'Unknown Logo Fallback', short: 'OK', logo: 'unknown-asset', percent: 70 },
          { label: 'Malicious SVG Payload', logo: '<svg onload=alert(1)>', percent: 40 },
          { label: 'Proto Key', logo: '__proto__', percent: 90 },
        ],
      },
    } as Record<string, unknown>)

    const { daemon } = await import('@/stores/daemon')
    const w = mount((await import('./PluginFooter.vue')).default, { attachTo: document.body })
    const meters = w.findAll('[data-testid="plugin-meter"]')
    expect(meters).toHaveLength(5)
    expect(w.html()).not.toContain('onload')
    expect(meters[0].find('[data-testid="plugin-meter-logo"]').attributes('data-logo')).toBe('hex-knot')
    for (let i = 1; i < meters.length; i++) {
      expect(meters[i].find('[data-testid="plugin-meter-logo"]').exists()).toBe(false)
    }
    expect(meters.map(m => m.find('[data-testid="plugin-meter-value"]').text())).toEqual([
      '80%', '50%', '70%', '40%', '90%',
    ])

    // Minimal mode remains unchanged.
    daemon.info!.pluginFooter!.variant = 'minimal'
    await vi.advanceTimersByTimeAsync(10)
    expect(w.find('[data-testid="plugin-meter"]').text()).toBe('80%')
    expect(w.find('[data-testid="plugin-meter-more"]').text()).toBe('+4')

    w.unmount()
  })

  it('renders brand logos in ResumeDialog rows', async () => {
    vi.useFakeTimers()
    const env = await bootTestPage({
      backends: {
        pi: { name: 'Pi', short: 'π', logo: 'block-monogram' },
        agy: { name: 'Antigravity CLI', short: '△', logo: 'rising-arch' },
      },
    } as Record<string, unknown>)
    const w = mount((await import('./ResumeDialog.vue')).default, {
      props: { cwd: '/p' },
      attachTo: document.body,
    })
    await env.reply(Methods.SessionsList, {
      sessions: [
        { logicalId: 'a', source: 'pi', nativeId: 'n1', file: '/p/a.jsonl', name: 'Pi history', cwd: '/p', modified: 200 },
        { logicalId: 'b', source: 'agy', nativeId: 'n2', file: '', name: 'Agy history', cwd: '/p', modified: 100 },
      ],
    })
    const logos = Array.from(document.body.querySelectorAll('[data-testid="session-brand"] [data-testid="brand-icon"]'))
      .map(el => el.getAttribute('data-logo'))
    expect(logos).toEqual(['block-monogram', 'rising-arch'])
    w.unmount()
  })
})
