<script setup lang="ts">
/** 卡片底栏左边的说明（原型的 .cft 小字）。 */
import MenuIcon from '../../components/MenuIcon.vue'
</script>

<template>
  <span class="note"><MenuIcon
    name="info"
    :size="14"
  /><span><slot /></span></span>
</template>

<style scoped>
.note { flex: 1; min-width: 0; display: flex; align-items: center; gap: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); }
.note svg { flex: none; }
</style>
