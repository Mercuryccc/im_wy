<script setup lang="ts">
/** 卡片里的数据还没取到时占住位置：正在读取，或没有取到、可以重试。 */
defineProps<{ what: string; failed: boolean }>()
defineEmits<{ retry: [] }>()
</script>

<template>
  <p class="wait-note">
    {{ failed ? `${what}没有取到。` : '正在读取…' }}<el-button
      v-if="failed"
      @click="$emit('retry')"
    >
      重试
    </el-button>
  </p>
</template>

<style scoped>
.wait-note { min-height: 304px; margin: 0; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 12px; font-size: 13px; line-height: 20px; color: var(--ink3); }
</style>
