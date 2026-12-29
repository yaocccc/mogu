/** Keep title sweeps and session spinners in phase even when rows mount at different times. */
export function syncWorkingAnimations(root: Document = document): void {
  root.addEventListener('animationstart', (e) => {
    const target = e.target as Element | null
    const { animationName } = e as AnimationEvent
    if (!target?.getAnimations) return
    const sessionSpinner = animationName === 'spin' && target.classList.contains('mg-session-spinner')
    if (animationName !== 'mg-sweep' && !sessionSpinner) return
    for (const a of target.getAnimations()) {
      if ((a as CSSAnimation).animationName === animationName) a.startTime = 0
    }
  })
}
