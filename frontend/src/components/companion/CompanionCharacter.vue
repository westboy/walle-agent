<template>
  <div class="companion-character" :class="[`is-${status}`, { 'is-curious': curious }]" :data-state="status" role="img" :aria-label="label">
    <svg viewBox="0 0 256 256" aria-hidden="true">
      <ellipse class="character-shadow" cx="128" cy="226" rx="82" ry="12" />
      <g class="character-motion">
        <g class="character-tracks">
          <rect x="48" y="157" width="65" height="40" rx="20" />
          <rect x="143" y="157" width="65" height="40" rx="20" />
          <path class="character-tread-links" d="M65 173h10m-10 11h10" fill="none" stroke="var(--w-logo-tread)" stroke-width="5" stroke-linecap="round" />
          <path class="character-tread-links" d="M181 173h10m-10 11h10" fill="none" stroke="var(--w-logo-tread)" stroke-width="5" stroke-linecap="round" />
        </g>
        <g class="character-body">
          <path d="M118 111h20v30h-20z" fill="var(--w-logo-neck)" />
          <path d="M96 129h64l16 13v40a10 10 0 0 1-10 10H90a10 10 0 0 1-10-10v-40z" fill="var(--w-logo-body)" />
          <path d="M80 181h96v1a10 10 0 0 1-10 10H90a10 10 0 0 1-10-10z" fill="var(--w-logo-body-edge)" />
          <path v-if="status === 'working'" class="character-work-lines" d="M104 151h48M104 162h32" fill="none" stroke="var(--w-logo-feature)" stroke-width="6" stroke-linecap="round" />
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
          <g v-else class="character-eyes">
            <g class="character-eye">
              <circle cx="98" cy="87.5" r="12" fill="var(--w-logo-feature)" />
              <circle class="character-pupil" cx="100.5" cy="88" r="5.5" fill="var(--w-logo-visor)" />
            </g>
            <g class="character-eye">
              <circle cx="158" cy="87.5" r="12" fill="var(--w-logo-feature)" />
              <circle class="character-pupil" cx="160.5" cy="88" r="5.5" fill="var(--w-logo-visor)" />
            </g>
          </g>
        </g>
        <g v-if="status === 'thinking'" class="thinking-dots" fill="var(--w-color-primary)" aria-hidden="true">
          <circle cx="194" cy="42" r="3.5" />
          <circle cx="207" cy="34" r="3.5" />
          <circle cx="221" cy="25" r="3.5" />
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
      </g>
    </svg>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { companionStatusCopy, type CompanionStatus } from './copy'

const props = withDefaults(defineProps<{ status?: CompanionStatus; curious?: boolean }>(), { status: 'idle', curious: false })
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
.character-shadow { fill: color-mix(in srgb, var(--w-logo-visor) 12%, transparent); transform-box: fill-box; transform-origin: center; }
.character-motion { transform-box: view-box; transform-origin: 128px 220px; }
.character-tracks { fill: var(--w-logo-track); }
.character-tread-links { transform-box: fill-box; transform-origin: center; }
.character-head { transform-box: view-box; transform-origin: 128px 119px; transform: rotate(-7deg); }
.character-eye { transform-box: fill-box; transform-origin: center; }
.character-pupil { transform-box: fill-box; transform-origin: center; }
.character-work-lines { transform-box: fill-box; transform-origin: center; }
.thinking-dots circle { transform-box: fill-box; transform-origin: center; }
.status-badge { transform-box: fill-box; transform-origin: center; }
.resting-mark text { transform-box: fill-box; transform-origin: center; }
.is-thinking .character-head { transform: rotate(5deg); }
.is-working .character-head { transform: rotate(-2deg); }
.is-waiting .character-head { transform: rotate(-3deg) translateY(-3px); }
.is-done .character-head { transform: rotate(-5deg); }
.is-error .character-head { transform: rotate(11deg) translateY(5px); }
.is-resting .character-head { transform: rotate(17deg) translate(7px, 13px); }
.status-badge circle { fill: var(--w-color-warning); }
.status-badge path { fill: none; stroke: var(--w-color-on-primary); stroke-width: 6; stroke-linecap: round; stroke-linejoin: round; }
.status-badge.is-success circle { fill: var(--w-color-success); }
.status-badge.is-error circle { fill: var(--w-color-danger); }
.resting-mark text { fill: var(--w-color-primary); font-family: var(--w-font-family); font-size: 24px; font-weight: 700; }

@media (prefers-reduced-motion: no-preference) {
  .character-motion { animation: companion-breathe 4.8s ease-in-out infinite; }
  .character-shadow { animation: companion-shadow-breathe 4.8s ease-in-out infinite; }
  .character-eye { animation: companion-blink 7.4s ease-in-out infinite; }
  .character-eye:nth-child(2) { animation-delay: 40ms; }
  .character-pupil { animation: companion-look 9.6s ease-in-out infinite; }
  .is-idle .character-head { animation: companion-head-idle 9.6s ease-in-out infinite; }
  .is-curious.is-idle .character-head { animation: companion-head-curious 1.8s cubic-bezier(.2, .8, .2, 1) both; }
  .is-curious.is-idle .character-pupil { animation: companion-look-curious 1.8s ease-in-out both; }
  .is-thinking .character-motion,
  .is-thinking .character-shadow { animation-duration: 3.6s; }
  .is-thinking .character-head { animation: companion-head-think 3.8s ease-in-out infinite; }
  .is-thinking .character-eye { animation-duration: 5.4s; }
  .is-thinking .character-tread-links { animation: companion-treads-roll 2.4s linear infinite; }
  .thinking-dots circle { animation: companion-thought 1.8s ease-in-out infinite; }
  .thinking-dots circle:nth-child(2) { animation-delay: 180ms; }
  .thinking-dots circle:nth-child(3) { animation-delay: 360ms; }
  .is-working .character-motion,
  .is-working .character-shadow { animation-duration: 2.8s; }
  .is-working .character-head { animation: companion-head-work 1.8s ease-in-out infinite; }
  .is-working .character-eye { animation-duration: 4.8s; }
  .is-working .character-tread-links { animation: companion-treads-roll 1.25s linear infinite; }
  .character-work-lines { animation: companion-work-lines 1.4s ease-in-out infinite; }
  .is-waiting .character-motion { animation: companion-waiting-bob 3.2s ease-in-out infinite; }
  .is-waiting .character-head { animation: companion-head-wait 3.2s ease-in-out infinite; }
  .is-waiting .character-eye { animation-duration: 7s; }
  .is-waiting .character-tread-links { animation: companion-treads-roll 3.2s ease-in-out infinite; }
  .is-waiting .status-badge { animation: companion-badge-pulse 2.6s ease-in-out infinite; }
  .is-done .character-motion { animation: companion-done-bob 1.5s ease-in-out 2; }
  .is-done .character-head { animation: companion-head-done 1.5s ease-in-out 2; }
  .is-done .character-tread-links { animation: companion-treads-roll 1s ease-in-out 2; }
  .is-done .status-badge,
  .is-error .status-badge { animation: companion-badge-pop 550ms cubic-bezier(.2, .8, .2, 1) both; }
  .is-error .character-motion,
  .is-error .character-shadow { animation-duration: 5.6s; }
  .is-error .character-head { animation: companion-head-error 5.6s ease-in-out infinite; }
  .is-resting .character-motion { animation: companion-rest-breathe 6.8s ease-in-out infinite; }
  .is-resting .character-head { animation: companion-head-rest 6.8s ease-in-out infinite; }
  .is-resting .character-shadow { animation-duration: 6.8s; }
  .resting-mark text:nth-child(1) { animation: companion-zzz 3.6s ease-in-out infinite; }
  .resting-mark text:nth-child(2) { animation: companion-zzz 3.6s ease-in-out 1.2s infinite; }
  .character-tread-links:nth-of-type(2) { animation-delay: -320ms; }
}

@keyframes companion-breathe {
  0%, 100% { transform: translateY(0) scale(1); }
  50% { transform: translateY(-2px) scale(1.012); }
}
@keyframes companion-shadow-breathe {
  0%, 100% { transform: scale(1); opacity: 1; }
  50% { transform: scale(.96); opacity: .78; }
}
@keyframes companion-blink {
  0%, 36%, 42%, 46%, 52%, 100% { transform: scaleY(1); }
  39% { transform: scaleY(.08); }
  49% { transform: scaleY(.08); }
}
@keyframes companion-look {
  0%, 12%, 100% { transform: translate(0, 0); }
  22% { transform: translate(-1.6px, -.3px); }
  30% { transform: translate(-2px, -.6px); }
  42% { transform: translate(0, 0); }
  60% { transform: translate(1.6px, -.3px); }
  68% { transform: translate(2px, -.6px); }
  80% { transform: translate(0, 0); }
}
@keyframes companion-head-idle {
  0%, 10%, 100% { transform: rotate(-7deg) translateX(0) translateY(0) scaleX(1); }
  18% { transform: rotate(-10deg) translateX(-2px) translateY(-1px) scaleX(.99); }
  26% { transform: rotate(-12deg) translateX(-3px) translateY(-2px) scaleX(.985); }
  36% { transform: rotate(-8deg) translateX(-1px) translateY(0) scaleX(1); }
  48% { transform: rotate(-5deg) translateX(0) translateY(-1px) scaleX(1); }
  60% { transform: rotate(-2deg) translateX(2px) translateY(-1px) scaleX(.99); }
  68% { transform: rotate(0deg) translateX(3px) translateY(-2px) scaleX(.985); }
  80% { transform: rotate(-4deg) translateX(1px) translateY(0) scaleX(1); }
  90% { transform: rotate(-7deg) translateX(0) translateY(0) scaleX(1); }
}
@keyframes companion-head-curious {
  0%, 100% { transform: rotate(-7deg) translate(0, 0) scale(1); }
  38% { transform: rotate(-2deg) translate(2px, -3px) scale(1.025); }
  68% { transform: rotate(-10deg) translate(-1px, -2px) scale(1.015); }
}
@keyframes companion-look-curious {
  0%, 100% { transform: translate(0, 0); }
  38% { transform: translate(2px, -.8px); }
  68% { transform: translate(-1.4px, -.6px); }
}
@keyframes companion-head-think {
  0%, 100% { transform: rotate(5deg) translateX(0) translateY(0); }
  35% { transform: rotate(9deg) translateX(-1px) translateY(-2px); }
  68% { transform: rotate(2deg) translateX(2px) translateY(-1px); }
}
@keyframes companion-head-work {
  0%, 100% { transform: rotate(-2deg) translateX(0) translateY(0); }
  25% { transform: rotate(1deg) translateX(0) translateY(1px); }
  50% { transform: rotate(-1deg) translateX(-1px) translateY(1px); }
  75% { transform: rotate(2deg) translateX(1px) translateY(0); }
}
@keyframes companion-head-wait {
  0%, 100% { transform: rotate(-3deg) translateY(-3px); }
  50% { transform: rotate(0deg) translateY(-5px); }
}
@keyframes companion-head-done {
  0%, 100% { transform: rotate(-5deg) translateX(0) translateY(0); }
  35% { transform: rotate(-11deg) translateX(-1px) translateY(-3px); }
  68% { transform: rotate(-2deg) translateX(2px) translateY(-1px); }
}
@keyframes companion-head-error {
  0%, 60%, 100% { transform: rotate(11deg) translateX(0) translateY(5px); }
  18% { transform: rotate(8deg) translateX(0) translateY(5px); }
  30% { transform: rotate(13deg) translateX(-1px) translateY(5px); }
  42% { transform: rotate(9deg) translateX(1px) translateY(5px); }
}
@keyframes companion-head-rest {
  0%, 100% { transform: rotate(17deg) translate(7px, 13px); }
  50% { transform: rotate(15deg) translate(6px, 12px); }
}
@keyframes companion-thought {
  0%, 100% { opacity: .25; transform: translateY(2px); }
  50% { opacity: 1; transform: translateY(-2px); }
}
@keyframes companion-work-lines {
  0%, 100% { opacity: .55; transform: translateX(0); }
  50% { opacity: 1; transform: translateX(1px); }
}
@keyframes companion-treads-roll {
  0% { opacity: 0; transform: translateX(-7px); }
  18%, 82% { opacity: .9; }
  100% { opacity: 0; transform: translateX(7px); }
}
@keyframes companion-waiting-bob {
  0%, 100% { transform: translateY(0) scale(1); }
  50% { transform: translateY(-3px) scale(1.008); }
}
@keyframes companion-done-bob {
  0%, 100% { transform: translateY(0) scale(1); }
  45% { transform: translateY(-4px) scale(1.018); }
}
@keyframes companion-badge-pulse {
  0%, 100% { transform: scale(1); opacity: 1; }
  50% { transform: scale(1.06); opacity: .86; }
}
@keyframes companion-badge-pop {
  0% { transform: scale(.5); opacity: 0; }
  70% { transform: scale(1.12); opacity: 1; }
  100% { transform: scale(1); opacity: 1; }
}
@keyframes companion-rest-breathe {
  0%, 100% { transform: translateY(0) scale(1); }
  50% { transform: translateY(1px) scale(1.008); }
}
@keyframes companion-zzz {
  0%, 100% { opacity: .35; transform: translate(0, 2px); }
  50% { opacity: 1; transform: translate(2px, -3px); }
}

@media (prefers-reduced-motion: reduce) {
  .character-motion,
  .character-shadow,
  .character-eye,
  .character-pupil,
  .character-head,
  .character-work-lines,
  .character-tread-links,
  .thinking-dots circle,
  .status-badge,
  .resting-mark text { animation: none !important; }
}
</style>
