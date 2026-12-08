<template>
  <span class="loading-ring" aria-hidden="true"></span>
</template>

<style scoped>
.loading-ring {
  display: inline-block;
  width: 12px;
  height: 12px;
  flex-shrink: 0;
  border: 1.5px solid var(--w-color-border);
  border-top-color: currentColor;
  border-radius: 50%;
  vertical-align: middle;
  animation: loading-ring-turn 0.9s linear infinite;
}

@keyframes loading-ring-turn {
  to { transform: rotate(360deg); }
}

@media (prefers-reduced-motion: reduce) {
  .loading-ring { animation: none; }
}
</style>
