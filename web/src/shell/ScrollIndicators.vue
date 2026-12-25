<script setup lang="ts">
import { onMounted, onUnmounted, shallowRef } from 'vue'
import { scrollThumb } from '@/lib/scroll'

// Capture also reaches nested scrollers and popovers teleported to the body.
// Only measure the element that moved; leave all scrolling to the browser.
function measure(el: HTMLElement) {
  const { clientWidth: w, clientHeight: h, scrollWidth, scrollHeight } = el
  if (!w || !h || (scrollWidth <= w && scrollHeight <= h)) return
  const style = getComputedStyle(el)
  const x = scrollWidth > w && style.overflowX !== 'hidden'
  const y = scrollHeight > h && style.overflowY !== 'hidden'
  if (!x && !y) return
  const rect = el.getBoundingClientRect()
  const left = el === document.scrollingElement ? 0 : rect.left + el.clientLeft
  const top = el === document.scrollingElement ? 0 : rect.top + el.clientTop
  return {
    box: { left: left + 'px', top: top + 'px', width: w + 'px', height: h + 'px' },
    x: x && scrollThumb(w, scrollWidth, style.direction === 'rtl' ? scrollWidth - w + el.scrollLeft : el.scrollLeft),
    y: y && scrollThumb(h, scrollHeight, el.scrollTop),
  }
}

const active = shallowRef<ReturnType<typeof measure>>()
let timer: ReturnType<typeof setTimeout> | undefined
function onScroll(event: Event) {
  const el = event.target === document ? document.scrollingElement : event.target
  if (!(el instanceof HTMLElement) || el.dataset.scrollIndicator === 'persistent') return
  const next = measure(el)
  if (!next) return
  active.value = next
  clearTimeout(timer)
  timer = setTimeout(() => { active.value = undefined }, el.dataset.scrollIndicator === 'long' ? 3000 : 350)
}

onMounted(() => document.addEventListener('scroll', onScroll, { capture: true, passive: true }))
onUnmounted(() => {
  document.removeEventListener('scroll', onScroll, true)
  clearTimeout(timer)
})
</script>

<template>
  <Transition leave-active-class="motion-safe:transition-opacity" leave-to-class="opacity-0">
    <div
      v-if="active" aria-hidden="true" data-testid="scroll-indicators" :style="active.box"
      class="pointer-events-none fixed z-[70] text-(--mg-scroll)"
    >
      <div v-if="active.y" class="absolute right-px w-[3px] rounded-full bg-current" :style="{ top: active.y.start, height: active.y.length }" />
      <div v-if="active.x" class="absolute bottom-px h-[3px] rounded-full bg-current" :style="{ left: active.x.start, width: active.x.length }" />
    </div>
  </Transition>
</template>
