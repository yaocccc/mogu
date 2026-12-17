import { afterEach, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { h } from 'vue'
import Modal from '@/ui/Modal.vue'

afterEach(() => {
  document.body.innerHTML = ''
})

describe('modal', () => {
  it('leaves Escape to the input method while composing', async () => {
    const w = mount(Modal, { props: { title: 'Name' }, slots: { default: () => h('input') }, attachTo: document.body })
    const input = w.get('input')
    await input.trigger('keydown', { key: 'Escape', isComposing: true })
    await input.trigger('keydown', { key: 'Escape', keyCode: 229 })
    expect(w.emitted('close')).toBeUndefined()
    await input.trigger('keydown', { key: 'Escape' })
    expect(w.emitted('close')).toHaveLength(1)
    w.unmount()
  })
})
