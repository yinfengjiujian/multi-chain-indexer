<script setup lang="ts">
import { useToast } from '@/composables/useToast'

const { toastMessage } = useToast()
</script>

<template>
  <div v-if="toastMessage" class="toast">{{ toastMessage }}</div>
</template>
