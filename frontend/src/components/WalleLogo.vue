<template>
  <span ref="logoArea" class="walle-logo" :class="{ 'is-interactive': interactive }" aria-hidden="true" v-on="pointerHandlers">
    <span class="logo-mark">
      <svg viewBox="0 0 256 256">
        <rect x="8" y="8" width="240" height="240" rx="56" fill="var(--w-logo-tile)" stroke="var(--w-logo-tile-border)" stroke-width="2" />
        <g fill="var(--w-logo-track)">
          <rect x="48" y="157" width="65" height="40" rx="20" />
          <rect x="143" y="157" width="65" height="40" rx="20" />
        </g>
        <path d="M65 173h10m-10 11h10m106-11h10m-10 11h10" fill="none" stroke="var(--w-logo-tread)" stroke-width="5" stroke-linecap="round" />
        <path d="M118 111h20v30h-20z" fill="var(--w-logo-neck)" />
        <path d="M96 129h64l16 13v40a10 10 0 0 1-10 10H90a10 10 0 0 1-10-10v-40z" fill="var(--w-logo-body)" />
        <path d="M80 181h96v1a10 10 0 0 1-10 10H90a10 10 0 0 1-10-10z" fill="var(--w-logo-body-edge)" />
        <path d="M107 150l11 10-11 10m27 0h15" fill="none" stroke="var(--w-logo-feature)" stroke-width="6" stroke-linecap="round" stroke-linejoin="round" />
      </svg>
      <span class="logo-head">
        <svg viewBox="0 0 256 256">
          <path d="M74 57h108a22 22 0 0 1 22 22v16a22 22 0 0 1-22 22h-26l-12 5h-32l-12-5H74a22 22 0 0 1-22-22V79a22 22 0 0 1 22-22z" fill="var(--w-logo-head)" />
          <rect x="63" y="68" width="130" height="39" rx="15" fill="var(--w-logo-visor)" />
          <g fill="var(--w-logo-feature)">
            <circle cx="98" cy="87.5" r="12" />
            <circle cx="158" cy="87.5" r="12" />
          </g>
        </svg>
        <svg class="logo-pupils" viewBox="0 0 256 256" fill="var(--w-logo-visor)">
          <circle cx="100.5" cy="88" r="5.5" />
          <circle cx="160.5" cy="88" r="5.5" />
        </svg>
      </span>
    </span>
  </span>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'

const props = defineProps<{ interactive?: boolean }>()
const logoArea = ref<HTMLElement | null>(null)
const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)')

function setPose(area: HTMLElement, x: number, y: number): void {
  const distance = Math.hypot(x, y)
  const pupilTravel = 5 / Math.max(1, distance)
  // 追踪时移除原画的静态视线偏移，避免瞳孔碰到虹膜边缘。
  const bias = Math.min(1, distance)
  const pupilX = x * pupilTravel - 2.5 * bias
  const pupilY = y * pupilTravel - 0.5 * bias

  area.style.setProperty('--logo-roll', `${-7 + 9 * x}deg`)
  area.style.setProperty('--logo-yaw', `${28 * x}deg`)
  area.style.setProperty('--logo-pitch', `${-16 * y}deg`)
  area.style.setProperty('--logo-gaze-x', `${100 * pupilX / 256}%`)
  area.style.setProperty('--logo-gaze-y', `${100 * pupilY / 256}%`)
}

function normalize(value: number, start: number, size: number): number {
  return Math.max(-1, Math.min(1, 2 * (value - start) / size - 1))
}

function followPointer(event: PointerEvent): void {
  if (event.pointerType === 'touch' || reducedMotion.matches) return
  const area = event.currentTarget as HTMLElement
  const { left, top, width, height } = area.getBoundingClientRect()
  setPose(area, normalize(event.clientX, left, width), normalize(event.clientY, top, height))
}

function resetPose(): void {
  if (logoArea.value) setPose(logoArea.value, 0, 0)
}

const pointerHandlers = computed(() => props.interactive ? {
  pointermove: followPointer,
  pointerleave: resetPose,
  pointercancel: resetPose,
} : {})

watch(() => props.interactive, (interactive, _previous, onCleanup) => {
  if (!interactive) {
    resetPose()
    return
  }
  reducedMotion.addEventListener('change', resetPose)
  window.addEventListener('blur', resetPose)
  onCleanup(() => {
    reducedMotion.removeEventListener('change', resetPose)
    window.removeEventListener('blur', resetPose)
  })
}, { immediate: true })
</script>

<style scoped>
.walle-logo {
  display: inline-grid;
  place-items: center;
  flex-shrink: 0;
}
.logo-mark {
  position: relative;
  width: var(--w-logo-size, 24px);
  aspect-ratio: 1;
  pointer-events: none;
  user-select: none;
}
.logo-mark svg, .logo-head {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
}
.logo-head {
  /* 颈部支点位于原画的 (128, 119)。 */
  transform-origin: 50% 46.484375%;
  transform: rotate(-7deg);
}

@media (prefers-reduced-motion: no-preference) {
  .is-interactive .logo-head {
    transform: perspective(360px) rotate(var(--logo-roll, -7deg))
      rotateY(var(--logo-yaw, 0deg)) rotateX(var(--logo-pitch, 0deg));
    transition: transform 180ms cubic-bezier(.2, .65, .25, 1);
  }
  .is-interactive .logo-pupils {
    transform: translate(var(--logo-gaze-x, 0%), var(--logo-gaze-y, 0%));
    transition: transform 150ms ease-out;
  }
}
</style>
