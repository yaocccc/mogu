import { registerRegion } from '@/ext'
import SubsessionPage from './SubsessionPage.vue'

export function install(): void {
  registerRegion('tool.subsession', SubsessionPage)
}
