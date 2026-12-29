<template>
  <div class="companion-character" :class="`is-${status}`" :data-state="status" role="img" :aria-label="label">
    <svg viewBox="0 0 256 256" aria-hidden="true">
      <ellipse class="character-shadow" cx="128" cy="226" rx="82" ry="12" />
      <g class="character-tracks">
        <rect x="48" y="157" width="65" height="40" rx="20" />
        <rect x="143" y="157" width="65" height="40" rx="20" />
        <path d="M65 173h10m-10 11h10m106-11h10m-10 11h10" fill="none" stroke="var(--w-logo-tread)" stroke-width="5" stroke-linecap="round" />
      </g>
      <g class="character-body">
        <path d="M118 111h20v30h-20z" fill="var(--w-logo-neck)" />
        <path d="M96 129h64l16 13v40a10 10 0 0 1-10 10H90a10 10 0 0 1-10-10v-40z" fill="var(--w-logo-body)" />
        <path d="M80 181h96v1a10 10 0 0 1-10 10H90a10 10 0 0 1-10-10z" fill="var(--w-logo-body-edge)" />
        <path v-if="status === 'working'" d="M104 151h48M104 162h32" fill="none" stroke="var(--w-logo-feature)" stroke-width="6" stroke-linecap="round" />
        <path v-else-if="status === 'done'" d="m105 151 10 10 20-20m11 10h15" fill="none" stroke="var(--w-logo-feature)" stroke-width="6" stroke-linecap="round" stroke-linejoin="round" />
        <path v-else-if="status === 'waiting'" d="M116 149h24v22h-24z" fill="none" stroke="var(--w-logo-feature)" stroke-width="5" stroke-linejoin="round" />
        <path v-else d="m107 150 11 10-11 10m27 0h15" fill="none" stroke="var(--w-logo-feature)" stroke-width="6" stroke-linecap="round" stroke-linejoin="round" />
      </g>
      <g class="character-head">
        <path d="M74 57h108a22 22 0 0 1 22 22v16a22 22 0 0 1-22 22h-26l-12 5h-32l-12-5H74a22 22 0 0 1-22-22V79a22 22 0 0 1 22-22z" fill="var(--w-logo-head)" />
        <rect x="63" y="68" width="130" height="39" rx="15" fill="var(--w-logo-visor)" />
        <g v-if="status === 'resting'" fill="none" stroke="var(--w-logo-feature)" stroke-width="5" stroke-linecap="round">
          <path d="M86 87h24m36 0h24" />
        </g>
        <g v-else-if="status === 'done'" fill="none" stroke="var(--w-logo-feature)" stroke-width="5" stroke-linecap="round">
          <path d="M86 90q12-14 24 0m36 0q12-14 24 0" />
        </g>
        <g v-else-if="status === 'error'" fill="none" stroke="var(--w-logo-feature)" stroke-width="5" stroke-linecap="round">
          <path d="m86 82 24 6m36 0 24-6" />
        </g>
        <g v-else fill="var(--w-logo-feature)">
          <circle cx="98" cy="87.5" r="12" />
          <circle cx="158" cy="87.5" r="12" />
          <g fill="var(--w-logo-visor)">
            <circle cx="100.5" cy="88" r="5.5" />
            <circle cx="160.5" cy="88" r="5.5" />
          </g>
        </g>
      </g>
      <g v-if="status === 'waiting'" class="status-badge">
        <circle cx="206" cy="58" r="24" />
        <path d="M206 44v16m0 8v1" />
      </g>
      <g v-else-if="status === 'done'" class="status-badge is-success">
        <circle cx="206" cy="58" r="24" />
        <path d="m195 58 7 7 15-16" />
      </g>
      <g v-else-if="status === 'error'" class="status-badge is-error">
        <circle cx="206" cy="58" r="24" />
        <path d="M198 51q2-10 12-8 10 1 7 11-2 6-10 10m1 10v1" />
      </g>
      <g v-else-if="status === 'resting'" class="resting-mark">
        <text x="194" y="72">z</text>
        <text x="214" y="52">z</text>
      </g>
    </svg>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { companionStatusCopy, type CompanionStatus } from './copy'

const props = withDefaults(defineProps<{ status?: CompanionStatus }>(), { status: 'idle' })
const label = computed(() => `小瓦，${companionStatusCopy[props.status]}`)
</script>

<style scoped>
.companion-character {
  width: min(160px, 66.666%);
  aspect-ratio: 1;
  pointer-events: none;
  user-select: none;
  filter: drop-shadow(0 10px 18px color-mix(in srgb, var(--w-logo-visor) 18%, transparent));
}
.companion-character svg { display: block; width: 100%; height: 100%; overflow: visible; }
.character-shadow { fill: color-mix(in srgb, var(--w-logo-visor) 12%, transparent); }
.character-tracks { fill: var(--w-logo-track); }
.character-head { transform-origin: 50% 46%; transform: rotate(-7deg); }
.is-thinking .character-head { transform: rotate(5deg); }
.is-waiting .character-head { transform: rotate(-3deg) translateY(-3px); }
.is-error .character-head { transform: rotate(11deg) translateY(5px); }
.is-resting .character-head { transform: rotate(17deg) translate(7px, 13px); }
.status-badge circle { fill: var(--w-color-warning); }
.status-badge path { fill: none; stroke: var(--w-color-on-primary); stroke-width: 6; stroke-linecap: round; stroke-linejoin: round; }
.status-badge.is-success circle { fill: var(--w-color-success); }
.status-badge.is-error circle { fill: var(--w-color-danger); }
.resting-mark text { fill: var(--w-color-primary); font-family: var(--w-font-family); font-size: 24px; font-weight: 700; }
</style>
