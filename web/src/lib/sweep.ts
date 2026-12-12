/**
 * Working titles (.mg-sweep) sweep in phase. A CSS animation starts when its
 * class is applied, so sessions that began working at different moments
 * would each sweep on their own beat; pinning every sweep to the origin of
 * the document timeline puts them on one.
 */
export function syncSweeps(root: Document = document): void {
  root.addEventListener('animationstart', (e) => {
    const target = e.target as Element | null
    if ((e as AnimationEvent).animationName !== 'mg-sweep' || !target?.getAnimations) return
    for (const a of target.getAnimations()) {
      if ((a as CSSAnimation).animationName === 'mg-sweep') a.startTime = 0
    }
  })
}
