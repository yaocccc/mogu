import { foldChoices } from '@/ui/folds'

/** Transcript blocks use their own defaults until the user makes a choice. */
const choices = foldChoices(2000)
export const { get: isExpanded, set: setExpanded, clear: clearExpanded } = choices

export function moveGroupFolds(scope: string, from: string, to: string) {
  if (from === to) return
  for (const prefix of [scope, 'earlier:' + scope]) {
    if (!choices.has(prefix + from)) continue
    // Preserve explicit choices on the surviving header, including false.
    if (!choices.has(prefix + to)) setExpanded(prefix + to, isExpanded(prefix + from, false))
    clearExpanded(prefix + from)
  }
}
