import { foldChoices } from '@/ui/folds'

/** Transcript blocks use their own defaults until the user makes a choice. */
export const { get: isExpanded, set: setExpanded, clear: clearExpanded } = foldChoices(2000)
