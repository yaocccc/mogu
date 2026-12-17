import { registerRegion } from '@/ext'
import InspectorFrame from './InspectorFrame.vue'

export function install(): void {
  registerRegion('inspector', InspectorFrame)
}
