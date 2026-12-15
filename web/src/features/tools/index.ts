import { registerToolCard } from '@/ext'
import OutputCard from './OutputCard.vue'
import GenericToolDetail from './GenericToolDetail.vue'
import FileCard from './FileCard.vue'

/**
 * Tool cards: the built-in tools (bash, read, edit, write, codemode) and the
 * generic fallback ("*"). All share GenericToolDetail as their "View ↗"
 * page. Other features may register more specific cards (Worker, questions,
 * plans…); later and matcher-based registrations win.
 */
export function install(): void {
  for (const [name, card] of Object.entries({
    '*': OutputCard, bash: OutputCard, read: FileCard, edit: FileCard, write: FileCard, fileChange: FileCard, codemode: OutputCard,
  })) registerToolCard(name, { card, detail: GenericToolDetail })
}
