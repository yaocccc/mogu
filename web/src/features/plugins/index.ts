import { registerRegion } from '@/ext'
import DisplayCard from './DisplayCard.vue'
import DisplayDetail from './DisplayDetail.vue'
import DisplayBlocks from './DisplayBlocks.vue'

export function install(): void {
  registerRegion('tool.display.card', DisplayCard)
  registerRegion('tool.display.detail', DisplayDetail)
  registerRegion('tool.display.blocks', DisplayBlocks)
}
