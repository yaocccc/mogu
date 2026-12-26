// Run: npm run e2e -- e2e/worktrees.spec.mjs
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdirSync, readFileSync } from 'node:fs'
import { basename, join } from 'node:path'
import { test } from 'node:test'
import { afterLayout, browserFixture, shot, startDraft, waitBeforeDeadline } from './helpers.mjs'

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
  await setup.or(picker).waitFor()
  if (await setup.isVisible()) await setup.click()
  else {
    await picker.click()
    await page.getByTestId('project-add').click()
  }
  await page.getByTestId('project-path').fill(cwd)
  await page.getByTestId('project-name').fill(name)
  await page.getByTestId('project-save').click()
  await page.getByTestId('project-form').waitFor({ state: 'detached' })
  await page.getByTestId('project-name-label').filter({ hasText: name }).waitFor()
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

test('linked checkouts belong to one project; only Send starts a session, and Recents reopens each checkout', async t => {
  const sessions = []
  const worktreeRequests = []
  let discoveredPlain = false
  function onSocket(socket) {
    let discovery
    socket.on('framesent', ({ payload }) => {
      const { method, id, params } = JSON.parse(payload)
      if (method === 'session.new') sessions.push([params.cwd, params.projectCwd])
      if (method === 'worktrees.list') worktreeRequests.push(params.cwd)
      if (method === 'worktrees.list' && params.cwd === plain) discovery = id
    })
    socket.on('framereceived', ({ payload }) => {
      const { id, result } = JSON.parse(payload)
      if (discovery !== undefined && id === discovery && result?.worktrees?.length === 0) discoveredPlain = true
    })
  }
  const { page, context, errors } = await site.open(desktop, { home: true, onSocket })
  t.after(() => context.close())
  const byId = id => page.getByTestId(id)
  const picker = byId('draft-worktree')
  const input = byId('composer-input')
  const expected = []

  await addProject(page, plain, 'Notes')
  await startDraft(page)
  await waitBeforeDeadline(() => discoveredPlain, 10000, 'non-Git worktree discovery')
  await afterLayout(page)
  assert.equal(await picker.count(), 0)
  assert.equal(await input.isEditable(), true)

  async function checkProject() {
    assert.equal(await byId('project-name-label').innerText(), 'Orchard Web')
    assert.equal(await byId('project-header-path').getAttribute('title'), project)
  }
  async function checkDraft(cwd) {
    await picker.waitFor()
    assert.equal((await picker.innerText()).trim(), cwd === project ? 'Main workspace' : basename(cwd))
    assert.equal((await byId('draft-project').innerText()).trim(), 'Orchard Web')
    await byId('empty-session').getByText(project, { exact: true }).waitFor()
    await checkProject()
    assert.deepEqual(sessions, expected.map(([dir]) => [dir, project]), 'no session creation before Send')
  }
  async function recent(cwd) {
    const row = byId('history-row').filter({ has: byId('recent-worktree').filter({ hasText: basename(cwd) }) })
    const tag = row.getByTestId('recent-worktree')
    await tag.waitFor({ timeout: 15000 })
    assert.equal((await tag.innerText()).trim(), basename(cwd))
    assert.equal(await tag.getAttribute('title'), cwd)
    const prefix = await tag.boundingBox()
    const title = await row.getByTestId('history-title').boundingBox()
    assert.ok(prefix.y === title.y && prefix.x + prefix.width <= title.x, 'worktree precedes the title on the same line')
    return tag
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
    assert.equal(await byId('header-cwd').getAttribute('title'), cwd)
    await recent(cwd)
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
  await byId('header-project').waitFor()
  await input.fill('Fix the login form')
  await picker.click()
  await name.fill(basename(created))
  await checkLayout(page, 'worktree-menu', 'mobile-create')
  await create.click()
  await name.waitFor({ state: 'detached' })
  assert.equal((await picker.innerText()).trim(), basename(created))
  assert.equal(git(created, ['branch', '--show-current']), basename(created))
  await checkLayout(page, 'draft-worktree', 'mobile-selected')
  await page.setViewportSize(desktop)
  // The narrow layout keeps a hidden copy of the sidebar until Vue handles the resize.
  await byId('header-cwd').waitFor()
  await firstSend(created, 'Fix the login form')

  // Reload away from both sessions so a restored transcript cannot satisfy a Recents click.
  await page.reload()
  await checkDraft(project)
  for (const [cwd, message] of expected) {
    const tag = await recent(cwd)
    await tag.click()
    await byId('transcript').getByText(message, { exact: true }).waitFor()
    await byId('transcript').getByText('Fixture prompt completed').waitFor()
    assert.equal(await byId('header-cwd').getAttribute('title'), cwd)
    await checkProject()
  }
  await checkLayout(page, 'recent-list', 'desktop-reopened')
  assert.deepEqual(sessions, [[existing, project], [created, project]])
  assert.deepEqual(prompts(), expected, 'reopening must not replay either first turn')
  assert.deepEqual(errors, [])
})
