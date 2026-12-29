// Paging and keyboard selection need real Chromium geometry, not an
// existing sidebar project, writer or history from another test.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { join } from 'node:path'
import { browserFixture, setupProject, shot, waitBeforeDeadline } from './helpers.mjs'

const projDir = join(process.env.MOGU_E2E, 'proj')
const site = browserFixture()

test('Idle history can return to five entries before or after loading the last page', async t => {
  const rows = Array.from({ length: 21 }, (_, i) => ({ logicalId: 'recent-' + i, indexName: 'Session ' + i, nativeName: '', title: 'Session ' + i, cwd: projDir, modified: 30 - i }))
  const { context, page, errors } = await site.open({ width: 1024, height: 580 }, { routeRPC: () => ({
    request({ id, method, params }) {
      if (method === 'projects.list') return { id, result: { projects: [{ name: 'proj', cwd: projDir }] } }
      if (method !== 'sessions.list' || params.projectCwd || params.logicalIds || params.hidden) return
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
    assert.deepEqual(names, rows.slice(0, n).map(row => row.title))
  }
  await left.waitFor({ timeout: 5000 })
  await checkRows(5)
  const fold = page.getByTestId('recent-fold')
  assert.equal(await fold.getAttribute('aria-expanded'), 'true')
  const label = await fold.getByTestId('recent-label').boundingBox()
  const button = await fold.boundingBox()
  assert.ok(label.width > 0 && label.x >= button.x && label.x + label.width <= button.x + button.width)
  assert.ok(Math.abs(label.y + label.height / 2 - button.y - button.height / 2) <= 1)
  assert.equal(await fold.locator('svg').count(), 0)
  assert.equal(await page.getByTestId('active-fold').locator('svg').count(), 0)
  await fold.press('Enter')
  await list.waitFor({ state: 'detached' })
  assert.equal(await fold.getAttribute('aria-expanded'), 'false')
  assert.equal(await fold.locator('svg').count(), 0)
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

for (const grouping of ['status', 'project']) {
  test(`By ${grouping}: opening older saved history keeps it in place`, async t => {
    const sessions = Array.from({ length: 8 }, (_, i) => ({
      logicalId: `saved-${i}`, file: `/fixture/${i}`, indexName: `Saved ${i}`, nativeName: '', title: `Saved ${i}`, cwd: projDir, modified: 30 - i,
    }))
    const unassigned = { logicalId: 'unassigned', file: '/fixture/other', indexName: 'Unassigned', nativeName: '', title: 'Unassigned', cwd: '/other', modified: 10 }
    const workspace = grouping === 'project' ? [...sessions, unassigned] : sessions
    const older = sessions[6]
    const session = { ...older, session: 'opened' }
    const { context, page, errors } = await site.open(undefined, { routeRPC: () => ({
      request({ id, method, params }) {
        if (method === 'projects.list') return { id, result: { projects: [{ name: 'proj', cwd: projDir }] } }
        if (method === 'sessions.list' && !params.hidden) {
          const source = params.projectCwd ? sessions : workspace
          const rows = source.filter(s => !params.logicalIds || params.logicalIds.includes(s.logicalId))
          return { id, result: { sessions: rows, total: rows.length } }
        }
        if (method === 'session.open' && params.logicalId === older.logicalId) return { id, result: { session } }
        if (method === 'session.subscribe' && params.session === session.session) {
          return { id, result: { revision: 1, meta: session, items: [{ id: 'msg', role: 'user', text: 'Older transcript' }] } }
        }
      },
    }) })
    t.after(() => context.close())
    if (grouping === 'project') {
      await page.getByTestId('project-button').click()
      await page.getByTestId('group-project').click()
      await page.getByTestId('projects-heading').waitFor()
      const toggles = page.getByTestId('project-toggle')
      const proj = toggles.and(page.getByTitle(projDir, { exact: true }))
      const other = toggles.filter({ hasText: 'No project' })
      const row = name => page.getByTestId('history-title').filter({ hasText: name })
      async function checkGroups(projectOpen, otherOpen) {
        await other.waitFor()
        assert.equal(await proj.getAttribute('aria-expanded'), String(projectOpen))
        assert.equal(await other.getAttribute('aria-expanded'), String(otherOpen))
        await row(sessions[0].title).waitFor({ state: projectOpen ? 'visible' : 'hidden' })
        await row(unassigned.title).waitFor({ state: otherOpen ? 'visible' : 'hidden' })
        const spacing = await toggles.evaluateAll(buttons => buttons.map(button => {
          const style = getComputedStyle(button.closest('section'))
          return [style.marginTop, style.marginBottom, style.paddingTop, style.paddingBottom]
        }))
        assert.deepEqual(spacing, [projectOpen, otherOpen].map(open => ['0px', '0px', '0px', open ? '8px' : '0px']))
      }
      await checkGroups(false, false)
      await other.click()
      await checkGroups(false, true)
      await proj.click()
      await checkGroups(true, true)
      await page.reload()
      await checkGroups(true, true)
      await other.click()
      await checkGroups(true, false)
      await page.reload()
      await checkGroups(true, false)
    }
    await page.getByTestId('recent-load-more').click({ timeout: 5000 })
    const sidebar = page.getByTestId('sidebar')
    const titles = sidebar.locator('[data-testid="history-title"]:visible, [data-testid="active-title"]:visible')
    const saved = sidebar.getByTestId('history-row').filter({ hasText: older.title })
    await saved.waitFor({ timeout: 5000 })
    const expected = sessions.map(s => s.title)
    assert.deepEqual(await titles.allInnerTexts(), expected)
    await saved.getByTestId('session-entry').click()
    await page.getByText('Older transcript', { exact: true }).waitFor({ timeout: 5000 })
    const opened = sidebar.getByTestId('active-row').filter({ hasText: older.title })
    assert.equal(await opened.getByTestId('active-entry').getAttribute('aria-current', { timeout: 5000 }), 'page')
    await opened.hover()
    assert.equal(await opened.getByTestId('active-close').count(), 0)
    assert.ok(await opened.getByTestId('history-more').isVisible())
    assert.deepEqual(await titles.allInnerTexts(), expected)
    // Collapsing preserves the current chat past the five-row preview, not the visit.
    await page.getByTestId('recent-load-more').click()
    assert.deepEqual(await titles.allInnerTexts(), [...expected.slice(0, 5), older.title])
    await page.getByTestId('new-session').click()
    await page.getByTestId('empty-session').waitFor()
    assert.deepEqual(await titles.allInnerTexts(), expected.slice(0, 5))
    assert.deepEqual(errors, [])
  })
}

test('resume opens the keyboard selection after an older parent arrives on page two', async t => {
  const sessions = Array.from({ length: 20 }, (_, i) => ({
    logicalId: 's' + i, indexName: 'Session ' + i, nativeName: '', title: 'Session ' + i, cwd: '/p', modified: 30 - i,
    parentLogicalId: i === 0 ? 'parent' : undefined,
  }))
  let opened
  const { promise: second, resolve: release } = Promise.withResolvers()
  const { context, page, errors } = await site.open(undefined, { routeRPC: () => ({
    async request({ id, method, params }) {
      if (method === 'session.open') {
        opened = params.logicalId
        return { id, error: { code: 'not_found', message: 'fixture' } }
      }
      if (method !== 'sessions.list' || params.projectCwd || params.logicalIds) return
      if (!params.cursor) return { id, result: { total: 21, next: 'page2', sessions } }
      await second
      return { id, result: { total: 21, sessions: [{ logicalId: 'parent', indexName: 'Parent', nativeName: '', title: 'Parent', cwd: '/p', modified: 2 }] } }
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
    { logicalId: 'a', indexName: 'Alpha', nativeName: '', title: 'Alpha', file: '/fixture/a', cwd: '/p' },
    { logicalId: 'b', indexName: 'Beta', nativeName: '', title: 'Beta', deleteAll: 'members', cwd: '/other' },
  ]
  const { promise: slow, resolve: release } = Promise.withResolvers()
  const { context, page, errors } = await site.open({ width: 1280, height: 850 }, { routeRPC: () => ({
    async request({ method, params, id }) {
      if (method === 'sessions.delete') {
        deleted.push(params)
        return { id, result: {} }
      }
      if (method !== 'sessions.list' || params.limit !== 20 || !params.indexed) return
      if (params.hidden) {
        const sessions = archived.filter(s => !deleted.some(d => d.archivedId === s.logicalId)
          && (!params.query || s.title.includes(params.query)))
        return { id, result: { sessions, total: sessions.length } }
      }
      if (!params.projectCwd) await slow
      const sessions = params.projectCwd ? [] : Array.from({ length: params.limit }, (_, i) => ({
        logicalId: 'session-' + i, indexName: 'Session ' + i, nativeName: '', title: 'Session ' + i, cwd: '/p', source: i ? 'pi-one' : longBackend,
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
