import { registerToolCard } from '@/ext'
import GenericToolCard from './GenericToolCard.vue'
import GenericToolDetail from './GenericToolDetail.vue'
import BashCard from './BashCard.vue'
import ReadCard from './ReadCard.vue'
import ChangeCard from './ChangeCard.vue'
import CodemodeCard from './CodemodeCard.vue'

/**
 * Tool cards: the built-in tools (bash, read, edit, write, codemode) and the
 * generic fallback ("*"). All share GenericToolDetail as their "View ↗"
 * page. Other features may register more specific cards (Worker, questions,
 * plans…); later and matcher-based registrations win.
 */
export function install(): void {
  registerToolCard('*', { card: GenericToolCard, detail: GenericToolDetail })
  registerToolCard('bash', { card: BashCard, detail: GenericToolDetail })
  registerToolCard('read', { card: ReadCard, detail: GenericToolDetail })
  registerToolCard('edit', { card: ChangeCard, detail: GenericToolDetail })
  registerToolCard('write', { card: ChangeCard, detail: GenericToolDetail })
  registerToolCard('codemode', { card: CodemodeCard, detail: GenericToolDetail })
}
