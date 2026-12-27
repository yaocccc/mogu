import { mount } from '@vue/test-utils'
import { expect, it } from 'vitest'
import { Methods } from '@/protocol/types'
import { bootTestPage, flush, snapshot } from './helpers'

it('does not focus a phone composer on startup or fallback, and waits for a project to preview models', async () => {
  const { sessions, workspace, sock, pending } = await bootTestPage({ defaultCwd: '' })
  const { narrow, phoneKeyboard } = await import('@/lib/media')
  narrow.value = phoneKeyboard.value = true
  const AppShell = (await import('@/shell/AppShell.vue')).default
  const w = mount(AppShell, { attachTo: document.body })
  try {
    await flush()
    const editor = () => w.get('[data-testid="composer-input"]').element
    expect(document.activeElement).not.toBe(editor())
    expect(pending(Methods.ModelsPreview)).toBeUndefined()
    workspace.setCwd('/project')
    await flush()
    expect(pending(Methods.ModelsPreview)?.params).toEqual({ cwd: '/project' })
    const tab = sessions.openSession({ session: 'other', cwd: '/project' })!
    await flush()
    sessions.closeSession(tab.id)
    await flush()
    expect(sessions.sharedDraft.value?.cwd).toBe('/project')
    expect(document.activeElement).not.toBe(editor())
    expect(sock().methods()).not.toContain(Methods.SessionNew)
  } finally {
    w.unmount()
  }
})

it('keeps one local New session with centered project controls and a separate bottom composer', async () => {
  const projects = [{ name: 'Orchid', cwd: '/a' }, { name: 'Iris', cwd: '/b' }]
  const { sessions, workspace, sock, reply } = await bootTestPage({}, { projects })
  const { installFeatures } = await import('@/features')
  const AppShell = (await import('@/shell/AppShell.vue')).default
  installFeatures()
  const w = mount(AppShell, { attachTo: document.body })
  const find = (id: string) => w.find(`[data-testid="${id}"]`)
  try {
    const empty = find('empty-session').element
    expect(empty.contains(find('draft-project').element)).toBe(true)
    expect(empty.contains(find('composer-input').element)).toBe(false)
    expect(find('under-transcript').element.contains(find('composer-input').element)).toBe(true)
    expect(find('composer-input').exists()).toBe(true)
    workspace.selectProject(projects[1])
    await flush()
    expect(find('new-session').attributes('aria-current')).toBe('page')
    expect(w.findAll('nav [data-testid="new-session"]')).toHaveLength(1)
    expect(find('header-project').exists()).toBe(false)
    await find('new-session').trigger('click')
    await flush()
    expect(find('empty-session').element).toBe(empty)
    expect(find('draft-project').text()).toBe('Iris')
    expect(find('empty-session').get('bdi').attributes('title')).toBe('/b')
    expect(document.activeElement).toBe(find('composer-input').element)
    const dot = () => find('new-session').find('[data-testid="draft-dot"]').exists()
    expect(dot()).toBe(false)
    await find('composer-input').setValue('keep me')
    expect(dot()).toBe(true)
    expect(find('empty-session').element).toBe(empty)
    await find('new-session').trigger('click')
    await flush()
    expect(dot()).toBe(true)
    expect(sessions.activeTab.value?.draft).toBe('keep me')
    await find('composer-input').setValue('')
    expect(dot()).toBe(false)
    const { updateImages } = await import('@/features/composer/state')
    const draft = sessions.activeTab.value!
    updateImages(draft, [{ id: 'a', name: 'a.png', mimeType: 'image/png', data: 'QQ==', size: 1 }])
    await flush()
    expect(dot()).toBe(true)
    expect(find('empty-session').element).toBe(empty)
    updateImages(draft, [])
    await flush()
    expect(dot()).toBe(false)
    await find('composer-input').setValue('keep me')
    await find('draft-project').trigger('click')
    expect(find('project-list').exists()).toBe(false)
    const dialog = () => w.get('[role="dialog"]')
    expect(dialog().attributes('aria-modal')).toBe('true')
    expect(dialog().get('[aria-current="true"]').text()).toContain('Iris')
    expect(dialog().text()).toContain('/a')
    const orchid = dialog().findAll('button').find(b => b.text().includes('Orchid'))!
    expect(document.activeElement).toBe(orchid.element)
    await orchid.trigger('keydown', { key: 'ArrowDown' })
    expect(document.activeElement).toBe(dialog().get('[aria-current="true"]').element)
    await dialog().trigger('keydown', { key: 'Escape' })
    await flush()
    expect(document.activeElement).toBe(find('draft-project').element)
    for (const p of projects) {
      await find('draft-project').trigger('click')
      await dialog().findAll('button').find(b => b.text().includes(p.name))!.trigger('click')
      await flush()
      expect(find('draft-project').text()).toBe(p.name)
      expect(dot()).toBe(true)
      expect(sessions.activeTab.value).toBe(draft)
      expect(draft.cwd).toBe(p.cwd)
      expect(document.activeElement).toBe(find('composer-input').element)
      expect((find('composer-input').element as HTMLTextAreaElement).value).toBe('keep me')
      await reply(Methods.ProjectsUse, { projects })
    }
    await find('draft-project').trigger('click')
    await dialog().findAll('button').at(-1)!.trigger('click')
    await find('project-path').setValue('/c')
    await find('project-name').setValue('Rose')
    await find('project-save').trigger('click')
    const added = { projects: [...projects, { name: 'Rose', cwd: '/c' }] }
    await reply(Methods.ProjectsAdd, added)
    await reply(Methods.ProjectsUse, added)
    expect(find('draft-project').text()).toBe('Rose')
    expect(draft).toMatchObject({ cwd: '/c', draft: 'keep me' })
    expect(document.activeElement).toBe(find('composer-input').element)
    await find('draft-project').trigger('click')
    await dialog().findAll('button').find(b => b.text().includes('Iris'))!.trigger('click')
    await reply(Methods.ProjectsUse, added)
    expect(find('empty-session').element).toBe(empty)
    expect((find('composer-input').element as HTMLTextAreaElement).value).toBe('keep me')
    expect(sock().methods()).not.toContain(Methods.SessionNew)
    const tab = sessions.openSession({ session: 'empty', cwd: '/b' })!
    await reply(Methods.SessionSubscribe, snapshot('empty', 1, []))
    expect(find('draft-project').exists()).toBe(false)
    expect(find('composer-input').exists()).toBe(true)
    expect(find('empty-session').exists()).toBe(true)
    sessions.closeSession(tab.id)
    await flush()
    expect(find('draft-project').text()).toBe('Iris')
    expect(sessions.activeTab.value).toBe(draft)
    expect((find('composer-input').element as HTMLTextAreaElement).value).toBe('keep me')
  } finally {
    w.unmount()
  }
})
