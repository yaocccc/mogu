import { shallowRef } from 'vue'
import type { WebBundle } from '@/protocol/types'
import { androidBuild } from './android'

interface MoguUpdate {
  ready(options: { id: string }): Promise<{ updated: boolean }>
  install(options: Pick<WebBundle, 'id' | 'sha256' | 'bridge'> & { data: string }): Promise<void>
  restore(): Promise<void>
}

export const androidUpdate = shallowRef<{ plugin: MoguUpdate; updated: boolean }>()

// A successful local mount, not a network connection, completes a trial boot.
export async function androidReady() {
  const { registerPlugin } = await import('@capacitor/core')
  const plugin = registerPlugin<MoguUpdate>('MoguUpdate')
  const { updated } = await plugin.ready({ id: androidBuild })
  androidUpdate.value = { plugin, updated }
}
