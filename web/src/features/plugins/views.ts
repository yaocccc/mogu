import { markRaw, nextTick, watch } from 'vue'
import { oneLine } from '@/lib/format'
import type { PluginRunResult, PluginView } from '@/protocol/types'
import { bindingKey } from '@/stores/routes'
import { activeTab } from '@/stores/sessions'
import { closeLayer, openLayer, pushInspector, ui } from '@/stores/ui'
import { inspectBlocks } from './cards'
import { legacyText } from './panel'
import PluginViewShell from './PluginViewShell.vue'

let latest = 0

export function restoreFocus(target: Element | null) {
  void nextTick(() => {
    if (!ui.layers.length && document.activeElement === document.body && target instanceof HTMLElement && target.isConnected) {
      target.focus({ preventScroll: true })
    }
  })
}

function documentOf(result: PluginRunResult, blocks: boolean): PluginView | undefined {
  const view = result.open
  if (blocks && view && (view.container === 'modal' || view.container === 'inspector') &&
      typeof view.title === 'string' && oneLine(view.title) && view.blocks?.length && inspectBlocks(view.blocks)) return view
  if (result.panel && typeof result.panel.title === 'string') {
    const text = legacyText(result.panel)
    const title = oneLine(result.panel.title)
    if (title && text) return { container: 'modal', title, blocks: [{ kind: 'text', text }] }
  }
}

// A reply gets one chance to open. Even a temporary switch away or another
// dialog opening and closing while it is in flight invalidates that chance.
export function viewRequest(valid: () => boolean, trigger = document.activeElement, loadingLayer?: string) {
  const serial = ++latest
  const tab = activeTab.value
  const key = bindingKey(tab)
  const logical = tab?.logicalId
  const page = ui.inspector.at(-1)
  const current = () => activeTab.value === tab && bindingKey(tab) === key && tab?.logicalId === logical && valid()
  const eligible = () => current() && ui.inspector.at(-1) === page && ui.layers.at(-1)?.id === loadingLayer
  let pending = eligible()
  const stop = watch(eligible, () => { pending = false }, { flush: 'sync', once: true })

  const active = () => pending && serial === latest && eligible()
  function present(result: PluginRunResult, blocks: boolean, inPlace?: (view: PluginView) => void) {
    if (!active()) return false
    const doc = documentOf(result, blocks)
    if (!doc) return false
    pending = false
    stop()
    const view = markRaw(doc)
    if (view.container === 'modal') {
      if (inPlace) inPlace(view)
      else {
        const id = openLayer(PluginViewShell, { view })
        watch(() => current() && ui.layers.at(-1)?.id === id, () => {
          closeLayer(id)
          restoreFocus(trigger)
        }, { flush: 'sync', once: true })
      }
    } else {
      const key = 'plugin-view:' + serial
      pushInspector({ key, title: oneLine(view.title), component: PluginViewShell, props: { view } })
      watch(() => current() && ui.inspector.some(p => p.key === key), () => {
        const i = ui.inspector.findIndex(p => p.key === key)
        if (i >= 0) ui.inspector.splice(i, 1)
        restoreFocus(trigger)
      }, { flush: 'sync', once: true })
    }
    return true
  }
  return { active, present, stop }
}
