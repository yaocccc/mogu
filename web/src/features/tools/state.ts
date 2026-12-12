import { cardFold, foldChoices } from '@/ui/folds'

const choices = foldChoices(2000)
export const isOpen = (id: string, fallback = false) => choices.get(id, fallback)
export const setOpen = choices.set
export const useCardFold = cardFold(choices)
export function toggleOpen(id: string, fallback = false) {
  setOpen(id, !isOpen(id, fallback))
}
