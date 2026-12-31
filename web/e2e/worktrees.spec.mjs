// Run: npm run e2e -- e2e/worktrees.spec.mjs
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdirSync, readFileSync } from 'node:fs'
import { basename, join } from 'node:path'
import { test } from 'node:test'
import { afterLayout, browserFixture, send, shot, startDraft, waitBeforeDeadline } from './helpers.mjs'

const root = process.env.MOGU_E2E ?? ''
const project = join(root, 'orchard')
const existing = join(root, 'review')
const created = join(root, 'state', 'worktrees', 'fix-login')
const plain = join(root, 'notes')
const desktop = { width: 1440, height: 900 }

function git(cwd, args, input = '') {
  return execFileSync('git', args, {
    cwd, input, encoding: 'utf8', env: { PATH: process.env.PATH, HOME: process.env.HOME, GIT_CONFIG_NOSYSTEM: '1' },
  }).trim()
}

const site = browserFixture(() => {
  assert.match(root, /^\/tmp\/mogu-e2e\.\w{6}$/)
  assert.equal(process.env.MOGU_TEST_DIR, root)
  assert.equal(process.env.HOME, join(root, 'home'))
  assert.equal(process.env.PI_BIN, join(process.env.MOGU_SRC, 'tests/fake_rpc.py'))
  mkdirSync(plain)
  mkdirSync(project)
  git(project, ['init', '-q', '-b', 'main', '--template='])
  // Seed an empty, deterministic HEAD without a checkout of the source repo or a user identity.
  const tree = git(project, ['mktree'])
  const author = 'Fixture <test@example.invalid> 1700000000 +0000'
  const head = git(project, ['hash-object', '-w', '-t', 'commit', '--stdin'],
    `tree ${tree}\nauthor ${author}\ncommitter ${author}\n\nfixture\n`)
  git(project, ['update-ref', 'HEAD', head])
  git(project, ['worktree', 'add', '-q', '-b', 'topic', existing])
  for (let i = 0; i < 12; i++) {
    const name = `task-${i}`
    git(project, ['worktree', 'add', '-q', '-b', name, join(root, name)])
  }
})

// Match prompts to the fake Pi process's actual working directory, not the UI or RPC request.
function prompts() {
  const rows = readFileSync(join(root, 'wire.jsonl'), 'utf8').split('\n').slice(0, -1).map(line => JSON.parse(line))
  const dirs = new Map(rows.filter(r => r.kind === 'start').map(r => [r.pid, r.cwd]))
  return rows.filter(r => r.kind === 'command' && r.command.type === 'prompt')
    .map(r => [dirs.get(r.pid), r.command.message])
    .filter(([cwd]) => [project, existing, created, plain].includes(cwd))
}

async function addProject(page, cwd, name) {
  const setup = page.getByTestId('project-setup')
  const picker = page.getByTestId('project-button')
  await picker.waitFor()
  const initial = await setup.isVisible()
  if (initial) await setup.click()
  else {
    await picker.click()
    await page.getByTestId('group-project').click()
    await page.getByTestId('projects-label').hover()
    await page.getByTestId('projects-add').click()
  }
  await page.getByTestId('project-path').fill(cwd)
  await page.getByTestId('project-name').fill(name)
  await page.getByTestId('project-save').click()
  await page.getByTestId('project-form').waitFor({ state: 'detached' })
  await page.waitForFunction(n => document.querySelector('[data-testid="project-button"]')?.dataset.project === n, name)
  if (!initial) {
    await picker.click()
    await page.getByTestId('group-status').click()
    await page.getByTestId('group-menu').waitFor({ state: 'hidden' })
  }
}

// Include clipping by scroll containers without scrolling the target into view.
function visibleFraction(locator) {
  return locator.evaluate(el => new Promise(resolve => {
    const observer = new IntersectionObserver(([entry]) => {
      observer.disconnect()
      resolve(entry.intersectionRatio)
    })
    observer.observe(el)
  }))
}

async function checkLayout(page, id, name) {
  await afterLayout(page)
  const box = await page.getByTestId(id).boundingBox()
  const { width, height } = page.viewportSize()
  assert.ok(box && box.x >= 0 && box.y >= 0 && box.x + box.width <= width && box.y + box.height <= height, `${id} fits the viewport`)
  await shot(page, `worktrees-${name}`)
}

test('linked checkouts belong to one project; only Send starts a session, and Idle reopens each checkout', async t => {
  const sessions = []
  const worktreeRequests = []
  const historyScopes = []
  let discoveredPlain = false
  function onSocket(socket) {
    let discovery
    socket.on('framesent', ({ payload }) => {
      const { method, id, params } = JSON.parse(payload)
      if (method === 'session.new') sessions.push([params.cwd, params.projectCwd])
      if (method === 'sessions.list') historyScopes.push(params?.projectCwd)
      if (method === 'worktrees.list') worktreeRequests.push(params.cwd)
      if (method === 'worktrees.list' && params.cwd === plain) discovery = id
    })
    socket.on('framereceived', ({ payload }) => {
      const { id, result } = JSON.parse(payload)
      if (discovery !== undefined && id === discovery && result?.worktrees?.length === 0) discoveredPlain = true
    })
  }
  const { page, context, errors } = await site.open(desktop, { onSocket })
  t.after(() => context.close())
  const byId = id => page.getByTestId(id)
  const picker = byId('draft-worktree')
  const input = byId('composer-input')
  const expected = []

  await addProject(page, plain, 'Notes')
  await waitBeforeDeadline(() => discoveredPlain, 10000, 'non-Git worktree discovery')
  await afterLayout(page)
  assert.equal(await picker.count(), 0)
  assert.equal(await input.isEditable(), true)

  async function checkProject() {
    assert.equal(await byId('project-button').getAttribute('data-project'), 'Orchard Web')
    assert.equal(await byId('project-button').getAttribute('data-cwd'), project)
  }
  async function checkHeader(cwd) {
    const label = byId('header-project')
    assert.equal(await label.innerText(), 'Orchard Web')
    assert.equal(await label.getAttribute('title'), cwd)
  }
  async function checkDraft(cwd) {
    await picker.waitFor()
    assert.equal(await byId('header-project').count(), 0)
    assert.equal((await picker.innerText()).trim(), cwd === project ? 'Main workspace' : basename(cwd))
    assert.equal((await byId('draft-project').innerText()).trim(), 'Orchard Web')
    const empty = byId('empty-session')
    await empty.getByText(project, { exact: true }).waitFor()
    const area = await empty.boundingBox()
    for (const control of [picker, byId('draft-project')]) {
      assert.ok(await control.evaluate(el => !!el.closest('[data-testid="empty-session"]')))
      const box = await control.boundingBox()
      assert.ok(Math.abs(box.x + box.width / 2 - area.x - area.width / 2) <= 1, 'centered draft picker')
      assert.ok(box.y + box.height <= (await input.boundingBox()).y, 'picker above composer')
    }
    await checkProject()
    assert.deepEqual(sessions, expected.map(([dir]) => [dir, project]), 'no session creation before Send')
  }
  async function recent(title, scope = page) {
    const label = scope.locator('.mg-sidebar-entry .row-label').filter({ hasText: title })
    await label.waitFor({ timeout: 15000 })
    assert.equal((await label.textContent()).trim(), scope === page ? 'Orchard Web/' + title : title, 'only status rows prefix the project, never the checkout')
    return label
  }
  async function firstSend(cwd, message) {
    await checkDraft(cwd)
    assert.equal(await input.inputValue(), message)
    const discoveries = worktreeRequests.length
    await byId('send').click()
    await byId('transcript').getByText('Fixture prompt completed').waitFor({ timeout: 15000 })
    assert.equal(worktreeRequests.length, discoveries, 'first send does not preflight checkout membership')
    expected.push([cwd, message])
    assert.deepEqual(prompts(), expected)
    await checkHeader(cwd)
    // Give the two fixture sessions distinct titles independent of their directories.
    await byId('stop').waitFor({ state: 'hidden' })
    await send(page, '/name ' + message)
    await recent(message)
    await checkProject()
    await startDraft(page)
    await checkDraft(project)
    assert.equal(await input.inputValue(), '')
  }

  assert.equal(await byId('draft-dot').count(), 0)
  await input.fill('Review the current change')
  await addProject(page, project, 'Orchard Web')
  await checkDraft(project)
  assert.equal(await input.inputValue(), 'Review the current change')
  await picker.click()
  const options = byId('worktree-option')
  const option = options.filter({ hasText: basename(existing) })
  const name = byId('worktree-name')
  const create = byId('worktree-create')
  await option.waitFor()
  await afterLayout(page)
  const { height } = await byId('worktree-menu').boundingBox()
  assert.ok(height <= 350, `desktop worktree menu is ${height}px tall, expected at most 350px`)
  await checkLayout(page, 'worktree-menu', 'desktop-picker')
  assert.equal(await options.count(), 14)
  assert.equal((await option.innerText()).trim(), basename(existing))
  assert.ok(await name.evaluate(el => el === document.activeElement))
  assert.ok(await create.isDisabled())
  assert.ok(await visibleFraction(create) >= 0.99)
  const task = options.filter({ hasText: 'task-0' })
  assert.equal((await task.innerText()).trim(), 'task-0')

  const last = options.last()
  assert.equal(await visibleFraction(last), 0)
  await page.keyboard.press('ArrowDown')
  assert.ok(await options.first().evaluate(el => el === document.activeElement))
  await page.keyboard.press('End')
  assert.ok(await last.evaluate(el => el === document.activeElement))
  assert.ok(await visibleFraction(last) >= 0.99, 'keyboard navigation reveals the last checkout')
  assert.ok(await visibleFraction(name) >= 0.99)
  assert.ok(await visibleFraction(create) >= 0.99)
  await name.fill(basename(existing).toUpperCase())
  assert.equal(await options.count(), 1)
  await option.click()
  await firstSend(existing, 'Review the current change')

  await page.setViewportSize({ width: 390, height: 844 })
  await byId('show-sidebar').waitFor()
  await input.fill('Fix the login form')
  // Removing a checkout leaves its branch behind. Reusing the name must
  // require explicit confirmation, even if the old tip already equals HEAD.
  const recycled = join(root, 'state', 'worktrees', 'recycled')
  git(project, ['worktree', 'add', '-q', '-b', 'recycled', recycled])
  git(project, ['worktree', 'remove', recycled])
  await picker.click()
  await name.fill('recycled')
  await create.click()
  const overwrite = byId('confirm-yes')
  await overwrite.waitFor()
  assert.ok(await byId('confirm-cancel').evaluate(el => el === document.activeElement))
  await page.keyboard.press('Tab')
  assert.ok(await overwrite.evaluate(el => el === document.activeElement))
  await page.keyboard.press('Tab')
  assert.ok(await overwrite.evaluate(el => el.closest('[role="dialog"]').contains(document.activeElement)))
  await page.keyboard.press('Shift+Tab')
  assert.ok(await overwrite.evaluate(el => el === document.activeElement))
  await page.keyboard.press('Shift+Tab')
  assert.ok(await byId('confirm-cancel').evaluate(el => el === document.activeElement))
  await overwrite.click()
  await name.waitFor({ state: 'detached' })
  assert.equal(git(recycled, ['branch', '--show-current']), 'recycled')
  await checkDraft(recycled)

  await picker.click()
  await name.fill(basename(created))
  await checkLayout(page, 'worktree-menu', 'mobile-create')
  await create.click()
  await name.waitFor({ state: 'detached' })
  assert.equal((await picker.innerText()).trim(), basename(created))
  assert.equal(git(created, ['branch', '--show-current']), basename(created))
  await checkDraft(created)
  await checkLayout(page, 'draft-worktree', 'mobile-selected')
  await page.setViewportSize(desktop)
  // The narrow layout keeps a hidden copy of the sidebar until Vue handles the resize.
  await byId('hide-sidebar').waitFor()
  await firstSend(created, 'Fix the login form')

  // Reload away from both sessions so a restored transcript cannot satisfy an Idle click.
  await page.reload()
  await checkDraft(project)
  for (const [, message] of expected) await recent(message)

  const discoveries = worktreeRequests.length
  await byId('project-button').click()
  const start = historyScopes.length
  await byId('group-project').click()
  await byId('group-menu').waitFor({ state: 'hidden' })
  await waitBeforeDeadline(() => [plain, project].every(cwd => historyScopes.includes(cwd, start)), 10000, 'history for both projects')
  const headings = byId('project-toggle')
  const section = name => page.locator('section').filter({ has: headings.filter({ hasText: name }) })
  await section('Notes').getByTestId('project-toggle').click()
  const orchard = headings.filter({ hasText: 'Orchard Web' })
  assert.equal(await orchard.getAttribute('aria-expanded'), 'false')
  await orchard.click()
  for (const [cwd, message] of expected) {
    await recent(message, section('Orchard Web'))
    assert.ok(!historyScopes.includes(cwd, start), 'history never scopes to a checkout')
  }
  assert.equal(await section('Orchard Web').locator('.mg-sidebar-entry').count(), 2)
  assert.equal(await headings.count(), 2, 'no checkout headings')
  assert.equal(worktreeRequests.length, discoveries, 'grouping needs no Git discovery')
  await byId('project-button').click()
  await byId('group-status').click()
  await byId('group-menu').waitFor({ state: 'hidden' })

  for (const [cwd, message] of expected) {
    const label = await recent(message)
    await label.click()
    await byId('transcript').getByText(message, { exact: true }).waitFor()
    await byId('transcript').getByText('Fixture prompt completed').waitFor()
    await checkHeader(cwd)
    await checkProject()
  }
  await checkLayout(page, 'recent-list', 'desktop-reopened')
  assert.deepEqual(sessions, [[existing, project], [created, project]])
  assert.deepEqual(prompts(), expected, 'reopening must not replay either first turn')
  assert.deepEqual(errors, [])
})
