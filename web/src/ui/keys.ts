/** Lists with text input may also accept the Emacs-style Ctrl+N / Ctrl+P shortcuts. */
export function listStep(e: KeyboardEvent, control = false) {
  if (e.key === 'ArrowDown' || (control && e.ctrlKey && e.key === 'n')) return 1
  if (e.key === 'ArrowUp' || (control && e.ctrlKey && e.key === 'p')) return -1
  return 0
}
