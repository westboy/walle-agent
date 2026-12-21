<template>
  <span class="loading-dot" aria-hidden="true"></span>
</template>

<style scoped>
.loading-dot {
  display: inline-block;
  width: 8px;
  height: 8px;
  flex-shrink: 0;
  border-radius: 50%;
  background: linear-gradient(135deg, var(--w-color-primary-hover), var(--w-color-primary) 48%, var(--w-color-info));
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--w-color-primary) 12%, transparent);
  vertical-align: middle;
}

@media (prefers-reduced-motion: no-preference) {
  .loading-dot { animation: loading-dot-pulse 1.2s ease-in-out infinite; }
}

@keyframes loading-dot-pulse {
  0%, 100% { opacity: 1; transform: scale(1); }
  50% { opacity: 0.55; transform: scale(0.82); }
}
</style>
