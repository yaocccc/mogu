import { afterEach, expect, it } from 'vitest'
import { DOMWrapper, enableAutoUnmount, mount } from '@vue/test-utils'
import { Codes, Methods, type Error as WireError, type WorktreesListResult } from '@/protocol/types'
import { bootTestPage, flush } from '../../../tests/helpers'

enableAutoUnmount(afterEach)

const project = { name: 'Orchid', cwd: '/p' }
const root = { cwd: '/p', branch: 'main' }
const linked = { cwd: '/trees/docs-guide', branch: 'docs/guide' }
const discovery = { defaultDir: '/trees', worktrees: [root, linked, { cwd: '/trees/review', head: '123456789' }] }
const page = new DOMWrapper(document.body)
const find = (id: string) => page.find(`[data-testid="${id}"]`)
const choices = () => page.findAll('[role="menuitemradio"]')

async function boot(result: WorktreesListResult = discovery) {
  const env = await bootTestPage({}, { projects: [project] })
  const { installFeatures } = await import('@/features')
  installFeatures()
  mount((await import('@/shell/AppShell.vue')).default, { attachTo: document.body })
  await find('new-session').trigger('click')
  await flush()
  expect(find('draft-worktree').exists()).toBe(false)
  await env.reply(Methods.WorktreesList, result)
  const creates = () => env.sock().sent.filter(f => f.method === Methods.WorktreesCreate)
  return { ...env, creates, tab: env.sessions.activeTab.value! }
}

async function openForm() {
  await find('draft-worktree').trigger('click')
  const input = find('worktree-name')
  expect(document.activeElement).toBe(input.element)
  expect(find('worktree-create').attributes('disabled')).toBeDefined()
  await input.setValue('  fix-login  ')
}

it('does not offer a worktree for a non-Git project', async () => {
  await boot({ worktrees: [] })
  expect(find('draft-project').text()).toBe('Orchid')
  expect(find('draft-worktree').exists()).toBe(false)
})

it('keeps one composer across project and checkout switches without saved-draft rows', async () => {
  const env = await boot()
  expect(find('draft-dot').exists()).toBe(false)
  await find('composer-input').setValue('unsent')
  expect(find('draft-dot').exists()).toBe(true)
  expect(find('empty-session').classes()).not.toContain('opacity-50')
  await find('draft-worktree').trigger('click')
  await env.reply(Methods.WorktreesList, discovery)
  await choices()[1].trigger('click')
  const text = () => (find('composer-input').element as HTMLTextAreaElement).value
  expect(text()).toBe('unsent')
  expect(env.tab.cwd).toBe(linked.cwd)
  env.workspace.selectProject({ name: 'Other', cwd: '/other' })
  await flush()
  expect(text()).toBe('unsent')
  expect(env.tab.cwd).toBe('/other')
  expect(env.pending(Methods.WorktreesList)?.params).toEqual({ cwd: '/other' })
  env.workspace.selectProject(project)
  await flush()
  await env.reply(Methods.WorktreesList, { worktrees: [{ cwd: '/other' }] })
  await env.reply(Methods.WorktreesList, discovery)
  expect(text()).toBe('unsent')
  expect(env.tab.cwd).toBe('/p')
  await find('draft-worktree').trigger('click')
  expect(choices()).toHaveLength(discovery.worktrees.length)
  expect(find('worktree-menu').text()).not.toMatch(/saved draft|已存草稿/i)
  expect(env.sock().methods()).not.toContain(Methods.SessionNew)
  expect(env.sock().methods()).not.toContain(Methods.SessionSubmit)
})

it('discovers a worktree checkout on entry even when projects arrive after the draft', async () => {
  const env = await bootTestPage({}, { projects: [project] })
  const tab = env.sessions.newDraft()
  env.sessions.setDraftWorktree(tab, linked.cwd)
  tab.draft = 'in memory'
  expect(env.pending(Methods.WorktreesList)).toBeUndefined()
  env.workspace.setCwd('')
  const picker = mount((await import('./WorktreePicker.vue')).default, { props: { tab }, attachTo: document.body })
  expect(env.pending(Methods.WorktreesList)).toBeUndefined()
  env.workspace.selectProject(project)
  await flush()
  expect(env.pending(Methods.WorktreesList)?.params).toEqual({ cwd: project.cwd })
  await env.reply(Methods.WorktreesList, discovery)
  expect(picker.text()).toContain('docs-guide')
  expect(picker.text()).not.toMatch(/missing|不存在|未找到/i)
})

it('refreshes on open, switches only the draft directory and lets a missing checkout be deselected', async () => {
  const env = await boot()
  await find('draft-worktree').trigger('click')
  await env.reply(Methods.WorktreesList, discovery)
  expect(find('draft-worktree').text()).toBe('Main workspace')
  expect(choices()[0].attributes('aria-checked')).toBe('true')
  expect(choices().map(choice => choice.text())).toEqual(['Main workspace', 'docs-guide', 'review'])
  expect(find('draft-worktree').attributes('title') ?? '').not.toContain(project.cwd)
  expect(choices()[1].attributes('title') ?? '').not.toContain(linked.cwd)
  await choices()[0].trigger('keydown', { key: 'ArrowDown' })
  expect(document.activeElement).toBe(choices()[1].element)
  await choices()[1].trigger('click')
  expect(document.activeElement).toBe(find('draft-worktree').element)
  expect(find('draft-worktree').text()).toBe('docs-guide')
  expect(find('draft-project').text()).toBe('Orchid')
  expect(find('empty-session').get('bdi').text()).toBe('/p')
  expect(env.tab.cwd).toBe(linked.cwd)
  await find('draft-worktree').trigger('click')
  await env.reply(Methods.WorktreesList, { worktrees: [root] })
  expect(find('draft-worktree').text()).toBe('docs-guide')
  expect(find('worktree-menu').text()).toMatch(/missing|不存在|未找到/i)
  expect(find('worktree-menu').text()).not.toContain(linked.cwd)
  expect(env.tab.cwd).toBe(linked.cwd)
  await choices()[0].trigger('click')
  expect(env.tab.cwd).toBe('/p')
  expect(env.creates()).toHaveLength(0)
  expect(env.sock().methods()).not.toContain(Methods.SessionNew)
})

it('creates once on explicit inline confirmation, selecting the returned checkout', async () => {
  const env = await boot()
  await openForm()
  expect(page.find('[role="dialog"]').exists()).toBe(false)
  expect(find('worktree-advanced').exists()).toBe(false)
  expect(env.creates()).toHaveLength(0)
  const confirm = find('worktree-create')
  await Promise.all([confirm.trigger('click'), confirm.trigger('click')])
  expect(env.creates().map(f => f.params)).toEqual([{ cwd: '/p', name: 'fix-login' }])
  expect(env.tab.cwd).toBe('/p')
  await env.reply(Methods.WorktreesCreate, { cwd: '/real/returned-tree', branch: 'fix-login' })
  await env.reply(Methods.WorktreesList, discovery) // A refresh from before creation cannot remove it.
  expect(find('draft-worktree').text()).toBe('returned-tree')
  expect(document.activeElement).toBe(find('draft-worktree').element)
  expect(env.tab.cwd).toBe('/real/returned-tree')
  expect(find('draft-project').text()).toBe('Orchid')
  expect(find('worktree-name').exists()).toBe(false)
  await find('draft-worktree').trigger('click')
  expect(find('worktree-menu').get('[aria-checked="true"]').text()).toBe('returned-tree')
  expect(env.sock().methods()).not.toContain(Methods.SessionNew)
})

it('filters case-insensitively by visible name, not branch or parent directory', async () => {
  const env = await boot()
  await find('draft-worktree').trigger('click')
  const input = find('worktree-name')
  await input.setValue('docs-guide')
  expect(find('worktree-create').attributes('disabled')).toBeDefined()
  await input.setValue('CS-Gu')
  expect(choices().map(choice => choice.text())).toEqual(['docs-guide'])
  await input.setValue('docs/guide')
  expect(choices()).toHaveLength(0)
  await input.setValue('trees')
  expect(choices()).toHaveLength(0)
  await input.trigger('keydown', { key: 'Enter' })
  expect(document.activeElement).toBe(find('worktree-create').element)
  await input.setValue('')
  expect(choices()).toHaveLength(3)
  await input.setValue('e')
  await input.trigger('keydown', { key: 'Enter' })
  expect(document.activeElement).toBe(choices()[0].element)
  expect(env.creates()).toHaveLength(0)
})

it('requires an explicit choice for duplicate worktree names', async () => {
  const env = await boot({ worktrees: [root, { cwd: '/a/review' }, { cwd: '/b/review' }] })
  await find('draft-worktree').trigger('click')
  const input = find('worktree-name')
  await input.setValue('review')
  await input.trigger('keydown', { key: 'Enter' })
  expect(env.tab.cwd).toBe(root.cwd)
  expect(document.activeElement).toBe(choices()[0].element)
  expect(find('worktree-create').attributes('disabled')).toBeDefined()
  expect(choices()[0].text()).toContain('/a/review')
  expect(choices()[1].text()).toContain('/b/review')
  await choices()[1].trigger('click')
  expect(env.tab.cwd).toBe('/b/review')
  expect(env.creates()).toHaveLength(0)
})

it('prefers the exact worktree name over Main workspace on Enter', async () => {
  const env = await boot({ worktrees: [root, { cwd: '/trees/main', branch: 'topic' }] })
  await find('draft-worktree').trigger('click')
  const input = find('worktree-name')
  await input.setValue('main')
  expect(choices().map(choice => choice.text())).toEqual(['Main workspace', 'main'])
  await input.trigger('keydown', { key: 'Enter' })
  expect(env.tab.cwd).toBe('/trees/main')
  expect(env.creates()).toHaveLength(0)
})

it('creates from the main project and keeps the selected checkout on conflict without retry', async () => {
  const env = await boot()
  await find('draft-worktree').trigger('click')
  await choices()[1].trigger('click')
  await openForm()
  await find('worktree-create').trigger('click')
  await env.fail(Methods.WorktreesCreate, Codes.Conflict, undefined, '\x1b[31munsafe output')
  expect(env.creates().map(f => f.params)).toEqual([{ cwd: '/p', name: 'fix-login' }])
  expect(find('worktree-menu').get('[role="alert"]').text()).toMatch(/name|名称|名字/i)
  expect(page.text()).not.toContain('unsafe output')
  expect(env.tab.cwd).toBe(linked.cwd)
  expect(find('draft-worktree').text()).toContain('docs-guide')
})

it('cancels by keyboard and hides the selector once a receipt or session owns the draft', async () => {
  const env = await boot()
  await openForm()
  await find('worktree-name').trigger('keydown', { key: 'Escape' })
  expect(document.activeElement).toBe(find('draft-worktree').element)
  expect(env.creates()).toHaveLength(0)
  env.tab.receipt = { operationId: 'pending', logicalId: '', state: 'unknown' }
  await flush()
  expect(find('draft-worktree').exists()).toBe(false)
  env.tab.receipt = undefined
  env.tab.session = 'created'
  await flush()
  expect(find('draft-worktree').exists()).toBe(false)
})

it('ignores a late reply from a previous connection even in the same project', async () => {
  const env = await boot()
  await openForm()
  await find('worktree-create').trigger('click')
  env.connection.connection.generation++
  await env.reply(Methods.WorktreesCreate, { cwd: '/stale/tree' })
  expect(find('worktree-name').exists()).toBe(false)
  expect(env.tab.cwd).toBe('/p')
  expect(find('draft-worktree').exists()).toBe(false)
  await env.reply(Methods.WorktreesList, { worktrees: [root, { cwd: '/stale/tree' }] }) // previous picker open
  expect(find('draft-worktree').exists()).toBe(false)
  await env.reply(Methods.WorktreesList, discovery)
  await find('draft-worktree').trigger('click')
  expect(choices().map(choice => choice.text())).toEqual(['Main workspace', 'docs-guide', 'review'])
  expect(env.creates()).toHaveLength(1)
})

it('does not retarget a sending draft when a create response arrives late', async () => {
  const env = await boot()
  await openForm()
  await find('worktree-create').trigger('click')
  env.tab.sending = true
  await env.reply(Methods.WorktreesCreate, linked)
  expect(env.tab.cwd).toBe('/p')
  expect(find('draft-worktree').exists()).toBe(false)
  expect(find('worktree-name').exists()).toBe(false)
})

const branchHead = '0123456789abcdef0123456789abcdef01234567'
const conflict = { code: Codes.Conflict, message: 'branch exists', branchHead }

async function createConflict(env: Awaited<ReturnType<typeof boot>>, error: WireError = conflict) {
  await find('worktree-create').trigger('click')
  env.sock().push({ id: env.creates().at(-1)!.id, error })
  await flush()
}

it('requires confirmation to reset an existing branch and sends its full tip only once', async () => {
  const env = await boot()
  await openForm()
  await createConflict(env)
  const params = { cwd: '/p', name: 'fix-login' }
  expect(env.creates().map(f => f.params)).toEqual([params])
  const panel = find('confirm-message')
  expect(panel.text()).toContain(params.name)
  expect(panel.text()).toContain(branchHead.slice(0, 12))
  expect(panel.text()).not.toContain(branchHead)
  expect(panel.text()).toContain('HEAD')
  expect(panel.text()).toContain('may be lost')
  expect(find('worktree-create').attributes('disabled')).toBeDefined()
  const confirm = find('confirm-yes')
  expect(document.activeElement).toBe(find('confirm-cancel').element)
  await confirm.trigger('keydown', { key: 'ArrowDown' })
  expect(document.activeElement).toBe(find('confirm-cancel').element)
  await confirm.trigger('keydown', { key: 'Tab' })
  expect(find('worktree-menu').exists()).toBe(true)
  await Promise.all([confirm.trigger('click'), confirm.trigger('click')])
  expect(env.creates().map(f => f.params)).toEqual([params, { ...params, overwriteBranchHead: branchHead }])
  env.sock().reply(env.creates()[1].id!, { cwd: '/trees/fix-login', branch: 'fix-login' })
  await flush()
  expect(env.tab.cwd).toBe('/trees/fix-login')
  expect(find('worktree-menu').exists()).toBe(false)
})

it('discards the old tip on cancel, edit or reconnect and never retries automatically', async () => {
  const env = await boot()
  await openForm()
  for (const action of ['cancel', 'escape', 'edit', 'reconnect']) {
    await createConflict(env)
    const cancel = find('confirm-cancel')
    expect(cancel.exists()).toBe(true)
    if (action === 'cancel') await cancel.trigger('click')
    if (action === 'escape') await cancel.trigger('keydown', { key: 'Escape' })
    if (action === 'edit') await find('worktree-name').setValue('other')
    if (action === 'reconnect') env.connection.connection.generation++
    await flush()
    expect(find('confirm-yes').exists()).toBe(false)
    expect(env.tab.cwd).toBe('/p')
  }
  expect(env.creates().map(f => f.params)).toEqual(['fix-login', 'fix-login', 'fix-login', 'other']
    .map(name => ({ cwd: '/p', name })))
})

it('warns once if the connection drops during a confirmed reset', async () => {
  const env = await boot()
  const { ui } = await import('@/stores/ui')
  await openForm()
  await createConflict(env)
  await find('confirm-yes').trigger('click')
  env.sock().drop()
  await flush()
  expect(find('worktree-menu').exists()).toBe(false)
  expect(env.creates()).toHaveLength(2)
  expect(ui.toasts.filter(t => t.text.includes('Check the worktrees and branches'))).toHaveLength(1)
  env.connection.disconnect()
})

it('does not offer overwrite for unrelated errors or stale responses', async () => {
  const env = await boot()
  await openForm()
  await createConflict(env, { ...conflict, code: Codes.BadRequest })
  expect(find('confirm-yes').exists()).toBe(false)
  expect(find('worktree-menu').get('[role="alert"]').text()).toBeTruthy()
  await find('worktree-create').trigger('click')
  env.connection.connection.generation++
  env.sock().push({ id: env.creates().at(-1)!.id, error: conflict })
  await flush()
  expect(find('confirm-yes').exists()).toBe(false)
  expect(env.creates()).toHaveLength(2)
})
