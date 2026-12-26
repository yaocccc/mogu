// Paging and keyboard selection need real Chromium geometry, not an
// existing sidebar project, writer or history from another test.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { join } from 'node:path'
import { browserFixture, setupProject, shot, waitBeforeDeadline } from './helpers.mjs'

const projDir = join(process.env.MOGU_E2E, 'proj')
const site = browserFixture()
const openSidebar = (viewport, opts) => site.open(viewport, { home: true, ...opts })

test('RECENTS can return to five entries before or after loading the last page', async t => {
  const rows = Array.from({ length: 21 }, (_, i) => ({ logicalId: 'recent-' + i, name: 'Session ' + i, cwd: projDir, modified: 30 - i }))
  const { context, page, errors } = await openSidebar({ width: 1024, height: 580 }, { routeRPC: () => ({
    request({ id, method, params }) {
      if (method === 'projects.list') return { id, result: { projects: [{ name: 'proj', cwd: projDir }] } }
      if (method !== 'sessions.list' || !params.projectCwd || params.logicalIds) return
      return { id, result: params.cursor ? { sessions: rows.slice(20), total: 21 } : { sessions: rows.slice(0, 20), next: '2', total: 21 } }
    },
  }) })
  t.after(() => context.close())
  const list = page.getByTestId('recent-list')
  const left = list.getByTestId('recent-load-more')
  const right = list.getByTestId('recent-collapse')
  const history = list.getByTestId('history-row')
  const checkRows = async n => {
    const names = await history.evaluateAll(items => items.map(row => row.querySelector('[data-testid="history-title"]').innerText.trim()))
    assert.deepEqual(names, rows.slice(0, n).map(row => row.name))
  }
  await left.waitFor({ timeout: 5000 })
  await checkRows(5)
  const fold = page.getByTestId('recent-fold')
  assert.equal(await fold.getAttribute('aria-expanded'), 'true')
  const label = await fold.getByTestId('recent-label').boundingBox()
  const arrow = await fold.locator('svg').boundingBox()
  assert.ok(label.width > 0 && label.x + label.width < arrow.x)
  assert.ok(Math.abs(label.y + label.height / 2 - arrow.y - arrow.height / 2) <= 1)
  await fold.press('Enter')
  await list.waitFor({ state: 'detached' })
  assert.equal(await fold.getAttribute('aria-expanded'), 'false')
  await fold.press('Space')
  await left.waitFor()
  assert.equal(await fold.getAttribute('aria-expanded'), 'true')
  await checkRows(5)
  assert.equal(await right.count(), 0)
  await left.click()
  await right.scrollIntoViewIfNeeded()
  const a = await left.boundingBox(), b = await right.boundingBox()
  assert.ok(a.y === b.y && a.x + a.width <= b.x && b.x + b.width === (await list.boundingBox()).x + (await list.boundingBox()).width)
  assert.equal(await right.locator('svg').count(), 0)
  await checkRows(20)
  await shot(page, 'sidebar-recent-partial')
  await right.click()
  await checkRows(5)
  assert.equal(await list.evaluate(el => el.scrollTop), 0)
  await left.click()
  await left.click()
  await waitBeforeDeadline(async () => (await history.count()) === 21, 5000, 'last page')
  await checkRows(21)
  assert.equal(await right.count(), 0)
  assert.match(await left.innerText(), /Show less|收起/)
  assert.equal(await left.locator('svg').count(), 1)
  await left.click()
  await checkRows(5)
  assert.equal(await list.evaluate(el => el.scrollTop), 0)
  assert.deepEqual(errors, [])
})

test('resume opens the keyboard selection after an older parent arrives on page two', async t => {
  const sessions = Array.from({ length: 20 }, (_, i) => ({
    logicalId: 's' + i, name: 'Session ' + i, cwd: '/p', modified: 30 - i,
    parentLogicalId: i === 0 ? 'parent' : undefined,
  }))
  let opened
  const { promise: second, resolve: release } = Promise.withResolvers()
  const { context, page, errors } = await openSidebar(undefined, { routeRPC: () => ({
    async request({ id, method, params }) {
      if (method === 'session.open') {
        opened = params.logicalId
        return { id, error: { code: 'not_found', message: 'fixture' } }
      }
      if (method !== 'sessions.list' || params.projectCwd || params.logicalIds) return
      if (!params.cursor) return { id, result: { total: 21, next: 'page2', sessions } }
      await second
      return { id, result: { total: 21, sessions: [{ logicalId: 'parent', name: 'Parent', cwd: '/p', modified: 2 }] } }
    },
  }) })
  t.after(() => { release(); return context.close() })
  await page.getByTestId('open-resume').click()
  await page.getByTestId('resume-all').click()
  const list = page.getByRole('listbox')
  const input = page.getByTestId('resume-filter')
  await list.getByRole('option').nth(19).waitFor({ state: 'attached' })
  const thumb = page.getByTestId('resume-scroll-thumb')
  await thumb.waitFor({ timeout: 3000 })
  const initial = await thumb.boundingBox()
  assert.equal(initial.width, 3)
  assert.equal(await list.evaluate(el => el.offsetWidth - el.clientWidth), 0)
  for (let i = 0; i < 17; i++) await input.press('ArrowDown')
  await waitBeforeDeadline(async () => (await thumb.boundingBox()).y > initial.y, 3000, 'search thumb tracks keyboard navigation')
  const selected = list.locator('[aria-selected="true"]')
  assert.match(await selected.innerText(), /Session 17/)
  release()
  await list.getByRole('option').nth(20).waitFor({ state: 'attached' })
  assert.match(await selected.innerText(), /Session 17/)
  await input.press('Enter')
  await waitBeforeDeadline(() => !!opened, 5000, 'session.open')
  assert.equal(opened, 's17')
  assert.deepEqual(errors, [])
})

test('resume keeps its geometry during loads and clears the entire archive', async () => {
  const deleted = []
  const longBackend = 'instance-with-a-very-long-name-'.repeat(4)
  const discovery = ['pi-one', 'pi-two', 'codex', longBackend].map(instance => ({ instance }))
  const archived = [
    { logicalId: 'a', name: 'Alpha', file: '/fixture/a', cwd: '/p' },
    { logicalId: 'b', name: 'Beta', deleteAll: 'members', cwd: '/other' },
  ]
  const { promise: slow, resolve: release } = Promise.withResolvers()
  const { context, page, errors } = await openSidebar({ width: 1280, height: 850 }, { routeRPC: () => ({
    async request({ method, params, id }) {
      if (method === 'sessions.delete') {
        deleted.push(params)
        return { id, result: {} }
      }
      if (method !== 'sessions.list' || params.limit !== 20 || !params.indexed) return
      if (params.hidden) {
        const sessions = archived.filter(s => !deleted.some(d => d.archivedId === s.logicalId)
          && (!params.query || s.name.includes(params.query)))
        return { id, result: { sessions, total: sessions.length } }
      }
      if (!params.projectCwd) await slow
      const sessions = params.projectCwd ? [] : Array.from({ length: params.limit }, (_, i) => ({
        logicalId: 'session-' + i, name: 'Session ' + i, cwd: '/p', source: i ? 'pi-one' : longBackend,
      })).filter(s => !params.source || s.source === params.source)
      return { id, result: { sessions, discovery, total: sessions.length } }
    },
  }) })
  try {
    await setupProject(page, 'proj')
    await page.getByTestId('open-resume').click()
    const dialog = page.getByRole('dialog').filter({ has: page.getByTestId('resume-filter') })
    const list = dialog.getByRole('listbox')
    await list.waitFor()
    const bounds = await dialog.boundingBox()
    const filterFocused = () => dialog.getByTestId('resume-filter').evaluate(el => document.activeElement === el)
    assert.equal(await filterFocused(), false, 'browsing sessions does not focus the search box')
    await page.getByTestId('resume-all').click()
    await page.getByTestId('resume-skeleton').waitFor()
    assert.equal(await filterFocused(), false, 'switching scopes does not move focus to search')
    assert.deepEqual(await dialog.boundingBox(), bounds)
    release()
    await list.getByRole('option').first().waitFor()
    assert.ok(await list.evaluate(el => el.scrollHeight > el.clientHeight))
    assert.deepEqual(await dialog.boundingBox(), bounds)
    const scopes = dialog.getByTestId('resume-scopes')
    const longTab = scopes.getByTitle(longBackend)
    await longTab.click()
    await list.getByText('Session 0', { exact: true }).waitFor()
    assert.equal(await list.getByRole('option').count(), 1)
    assert.deepEqual(await dialog.boundingBox(), bounds)
    await page.getByTestId('resume-current').click()
    await list.waitFor()
    await page.setViewportSize({ width: 360, height: 720 })
    const narrow = await dialog.boundingBox()
    assert.ok(await scopes.evaluate(el => el.scrollWidth > el.clientWidth))
    await page.getByTestId('resume-filter').press('Shift+Tab')
    await list.getByText('Session 0').waitFor()
    assert.equal(await longTab.getAttribute('aria-pressed'), 'true')
    assert.ok(await longTab.evaluate(el => {
      const bar = el.parentElement.getBoundingClientRect(), tab = el.getBoundingClientRect()
      return bar.left <= tab.left && tab.right <= bar.right && tab.width > 0
    }))
    const close = await dialog.locator('[data-close]').boundingBox()
    assert.ok(close.x + close.width <= narrow.width)
    assert.deepEqual(await dialog.boundingBox(), narrow)
    await page.setViewportSize({ width: 1280, height: 850 })
    await page.getByTestId('resume-archived').click()
    await page.getByTestId('resume-filter').fill('Alpha')
    await list.getByText('Alpha').waitFor()
    assert.equal(await list.getByRole('option').count(), 1, 'search hides Beta but clear still covers the full archive')
    assert.deepEqual(await dialog.boundingBox(), bounds)
    await page.getByTestId('resume-clear').click()
    await page.getByTestId('confirm-yes').click()
    await list.getByText(/No matching sessions|没有匹配的会话/).waitFor()
    assert.deepEqual(deleted, [{ archivedId: 'a' }, { archivedId: 'b', deleteAll: 'members' }])
    assert.deepEqual(await dialog.boundingBox(), bounds)
    assert.ok(await page.getByTestId('resume-clear').isDisabled())
    assert.deepEqual(errors, [])
  } finally {
    release()
    await context.close()
  }
})
