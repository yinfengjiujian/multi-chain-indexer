<script setup lang="ts">
defineProps<{
  variant: 'ok' | 'err' | 'muted' | 'token' | 'nft'
  dot?: boolean
}>()
</script>

<template>
  <span class="badge" :class="variant">
    <span v-if="dot" class="dot"></span>
    <slot />
  </span>
</template>
