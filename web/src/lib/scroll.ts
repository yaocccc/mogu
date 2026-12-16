/** Map a native scroll offset onto a thin overlay without shrinking the viewport. */
export function scrollThumb(view: number, total: number, offset: number, origin = 0) {
  if (!view || total <= view) return
  const length = Math.min(view, Math.max(24, view * view / total))
  const progress = Math.min(1, Math.max(0, offset / (total - view)))
  return { length: length + 'px', start: origin + (view - length) * progress + 'px' }
}
