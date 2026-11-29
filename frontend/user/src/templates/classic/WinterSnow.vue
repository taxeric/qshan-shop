<script setup lang="ts">
const flakes = Array.from({ length: 32 }, (_, index) => {
  const size = index % 7 === 0 ? 4 : index % 3 === 0 ? 3 : 2
  const duration = 10 + (index * 7 % 11)
  return {
    left: `${(index * 23.7 + index % 3 * 2.3) % 100}%`,
    '--flake-size': `${size}px`,
    '--flake-drift': `${index % 2 === 0 ? 22 + index : -24 - index}px`,
    '--flake-opacity': size === 4 ? .8 : .5,
    animationDuration: `${duration}s`,
    animationDelay: `-${(index * 1.71 % duration) + .5}s`,
  }
})
</script>

<template>
  <div aria-hidden="true" class="winter-snow">
    <span v-for="(flake, index) in flakes" :key="index" :style="flake" />
  </div>
</template>

<style scoped>
.winter-snow {
  position: fixed;
  inset: 0;
  z-index: 20;
  overflow: hidden;
  pointer-events: none;
}

.winter-snow > span {
  position: absolute;
  top: -8px;
  width: var(--flake-size);
  height: var(--flake-size);
  background: #d7eeff;
  opacity: var(--flake-opacity);
  animation: winter-fall linear infinite;
}

@keyframes winter-fall {
  from { transform: translate(0, 0); }
  to { transform: translate(var(--flake-drift), calc(100dvh + 16px)); }
}

@media (max-width: 640px) {
  .winter-snow > span:nth-child(n + 20) { display: none; }
}

@media (prefers-reduced-motion: reduce) {
  .winter-snow { display: none; }
}
</style>
