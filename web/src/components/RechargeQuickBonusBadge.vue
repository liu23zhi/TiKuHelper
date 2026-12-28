<template>
  <span v-if="text" class="recharge-hot-badge" aria-hidden="true">
    <span class="recharge-hot-badge__burst">
      <svg class="recharge-hot-badge__star" viewBox="0 0 28 28" focusable="false">
        <polygon points="14,0.8 17.2,6.2 23.4,4.2 21.7,10.5 27.3,13.6 21.8,17.0 23.8,23.2 17.5,21.5 14.2,27.2 10.9,21.6 4.7,23.6 6.5,17.3 0.8,14.2 6.3,10.8 4.4,4.6 10.7,6.4" />
      </svg>
      <span class="recharge-hot-badge__hot">HOT</span>
    </span>
    <span class="recharge-hot-badge__text">{{ text }}</span>
  </span>
</template>

<script>
export default {
  name: 'RechargeQuickBonusBadge',
  props: {
    text: {
      type: String,
      default: '',
    },
  },
}
</script>

<style scoped>
.recharge-hot-badge {
  position: absolute;
  top: -11px;
  right: -6px;
  z-index: 3;
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 2px 7px 2px 4px;
  border-radius: 999px;
  background: linear-gradient(135deg, #ff2442 0%, #ff5126 52%, #ff8a00 100%);
  color: #ffffff;
  font-size: 11px;
  font-weight: 700;
  line-height: 1.25;
  white-space: nowrap;
  letter-spacing: 0.01em;
  pointer-events: none;
  user-select: none;
  font-variant-numeric: tabular-nums;
  box-shadow:
    0 0 0 1.5px var(--console-surface, #ffffff),
    0 4px 10px rgba(255, 62, 34, 0.36);
  transform: rotate(1.2deg);
  transform-origin: center center;
  animation: recharge-hot-badge-pop 2.8s ease-in-out infinite;
}

.recharge-hot-badge::after {
  content: '';
  position: absolute;
  left: 11px;
  bottom: -4px;
  width: 7px;
  height: 7px;
  background: #ff452c;
  clip-path: polygon(0 0, 100% 0, 18% 100%);
  pointer-events: none;
}

.recharge-hot-badge__burst {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  margin: -5px 0 -5px -6px;
  flex-shrink: 0;
}

.recharge-hot-badge__star {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  fill: #ffe44d;
  stroke: #c81423;
  stroke-width: 1.4;
  stroke-linejoin: miter;
  filter: drop-shadow(0 1px 2px rgba(180, 20, 20, 0.35));
}

.recharge-hot-badge__hot {
  position: relative;
  z-index: 1;
  color: #9e0b16;
  font-size: 7px;
  font-weight: 900;
  letter-spacing: -0.04em;
  line-height: 1;
  transform: rotate(-7deg);
}

.recharge-hot-badge__text {
  position: relative;
  z-index: 1;
  text-shadow: 0 1px 1px rgba(145, 16, 16, 0.28);
}

@keyframes recharge-hot-badge-pop {
  0%, 100% {
    transform: rotate(1.2deg) translateY(0);
  }
  50% {
    transform: rotate(1.2deg) translateY(-1.5px);
  }
}

@media (prefers-reduced-motion: reduce) {
  .recharge-hot-badge {
    animation: none;
  }
}
</style>
