<script setup>
defineProps({ title: String, hint: String })
</script>

<template>
  <div class="blank">
    <svg viewBox="0 0 136 94" width="136" height="94" fill="none" aria-hidden="true">
      <defs>
        <pattern id="sprocket" width="10" height="6" patternUnits="userSpaceOnUse">
          <rect x="1" y="1" width="5" height="4" rx="1" fill="currentColor" />
        </pattern>
      </defs>
      <g transform="rotate(-10 68 45)">
        <rect x="11" y="14" width="102" height="66" rx="7" fill="currentColor" opacity=".10" />
        <path
          d="M17 22h90m-90 50h90"
          stroke="currentColor"
          opacity=".5"
          stroke-dasharray="5 5"
          stroke-width="3"
        />
      </g>
      <rect
        x="28"
        y="18"
        width="94"
        height="66"
        rx="6"
        fill="var(--paper)"
        stroke="currentColor"
        stroke-width="2"
      />
      <path d="M33 24h84v6H33zm0 48h84v6H33z" fill="url(#sprocket)" />
      <rect x="35" y="34" width="80" height="34" rx="3" fill="currentColor" opacity=".10" />
      <path d="M70 42v18l15-9z" fill="currentColor" />
    </svg>
    <h3>{{ title }}</h3>
    <p>{{ hint }}</p>
    <slot />
  </div>
</template>
