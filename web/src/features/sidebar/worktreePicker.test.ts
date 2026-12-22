import { afterEach, expect, it } from 'vitest'
import { DOMWrapper, enableAutoUnmount, mount } from '@vue/test-utils'
import { Codes, Methods, type WorktreesListResult } from '@/protocol/types'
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
  await find('worktree-new').trigger('click')
  expect(document.activeElement).toBe(find('worktree-name').element)
  expect(find('worktree-create').attributes('disabled')).toBeDefined()
  await find('worktree-name').setValue('fix-login')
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

it('discovers the restored checkout on entry even when projects arrive after the draft', async () => {
  const first = await bootTestPage({}, { projects: [project] })
  const draft = first.sessions.newDraft()
  first.sessions.setDraftWorktree(draft, linked.cwd)
  draft.draft = 'restore me'
  first.connection.disconnect()
  const env = await bootTestPage({}, { projects: [project], keepStorage: true })
  const tab = env.sessions.activeTab.value!
  expect(tab).toMatchObject({ cwd: linked.cwd, projectCwd: project.cwd, draft: 'restore me' })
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
  expect(find('draft-worktree').text()).toMatch(/Current directory\s*·\s*main/)
  expect(choices()[0].attributes('aria-checked')).toBe('true')
  expect(choices()[1].text()).toContain('docs/guide')
  expect(choices()[1].text()).toContain(linked.cwd)
  expect(choices()[2].text()).toMatch(/detached|分离/i)
  await choices()[0].trigger('keydown', { key: 'ArrowDown' })
  expect(document.activeElement).toBe(choices()[1].element)
  await choices()[1].trigger('click')
  expect(document.activeElement).toBe(find('draft-worktree').element)
  expect(find('draft-worktree').text()).toContain('docs-guide')
  expect(find('draft-project').text()).toBe('Orchid')
  expect(find('empty-session').get('bdi').text()).toBe('/p')
  expect(env.tab.cwd).toBe(linked.cwd)
  await find('draft-worktree').trigger('click')
  await env.reply(Methods.WorktreesList, { worktrees: [root] })
  expect(find('draft-worktree').text()).toMatch(/missing|不存在|未找到/i)
  expect(find('worktree-menu').text()).toContain(linked.cwd)
  expect(env.tab.cwd).toBe(linked.cwd)
  await choices()[0].trigger('click')
  expect(env.tab.cwd).toBe('/p')
  expect(env.creates()).toHaveLength(0)
  expect(env.sock().methods()).not.toContain(Methods.SessionNew)
})

it('previews project HEAD and creates once on explicit confirmation, selecting the returned checkout', async () => {
  const env = await boot()
  await openForm()
  const dialog = page.get('[role="dialog"]')
  expect(dialog.text()).toContain('main · HEAD')
  expect(dialog.text()).toContain('/trees/fix-login')
  expect(env.creates()).toHaveLength(0)
  const confirm = find('worktree-create')
  await Promise.all([confirm.trigger('click'), confirm.trigger('click')])
  expect(env.creates().map(f => f.params)).toEqual([{ cwd: '/p', name: 'fix-login' }])
  expect(env.tab.cwd).toBe('/p')
  await env.reply(Methods.WorktreesCreate, { cwd: '/real/returned-tree', branch: 'fix-login' })
  await env.reply(Methods.WorktreesList, discovery) // A refresh from before creation cannot remove it.
  expect(find('draft-worktree').text()).toMatch(/New\s*·\s*returned-tree\s*←\s*main/)
  expect(find('draft-worktree').text()).not.toMatch(/missing|不存在|未找到/i)
  expect(env.tab.cwd).toBe('/real/returned-tree')
  expect(find('draft-project').text()).toBe('Orchid')
  expect(find('worktree-name').exists()).toBe(false)
  expect(env.sock().methods()).not.toContain(Methods.SessionNew)
})

it('shows the chosen base only for the just-created worktree', async () => {
  const env = await boot()
  await openForm()
  await find('worktree-advanced').trigger('click')
  await find('worktree-base').setValue('v1')
  await find('worktree-create').trigger('click')
  await env.reply(Methods.WorktreesCreate, { cwd: '/trees/fix-login', branch: 'fix-login' })
  expect(find('draft-worktree').text()).toMatch(/New\s*·\s*fix-login\s*←\s*v1/)
  await find('draft-worktree').trigger('click')
  await choices()[1].trigger('click')
  expect(find('draft-worktree').text()).toMatch(/Worktree\s*·\s*docs-guide$/)
})

it('sends explicit overrides from the project, keeping the selected checkout on failure without retry', async () => {
  const env = await boot()
  await find('draft-worktree').trigger('click')
  await choices()[1].trigger('click')
  await openForm()
  await find('worktree-advanced').trigger('click')
  await find('worktree-base').setValue('v1')
  await find('worktree-branch').setValue('topic/login')
  await find('worktree-path').setValue('relative/login')
  await find('worktree-create').trigger('click')
  expect(env.creates()).toHaveLength(0)
  expect(page.get('[role="dialog"] [role="alert"]').text()).toMatch(/absolute|绝对/i)
  await find('worktree-path').setValue('/other/login')
  await find('worktree-create').trigger('click')
  await env.fail(Methods.WorktreesCreate, Codes.Conflict, undefined, '\x1b[31munsafe output')
  expect(env.creates().map(f => f.params)).toEqual([
    { cwd: '/p', name: 'fix-login', base: 'v1', branch: 'topic/login', path: '/other/login' },
  ])
  expect(page.get('[role="dialog"] [role="alert"]').text()).toMatch(/branch|分支/i)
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
  expect(find('worktree-menu').text()).not.toContain('/stale/tree')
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
