<script setup lang="ts">
/** 卡片上去另一个页面的链接（原型的 .lnk）。 */
import type { RouteLocationRaw } from 'vue-router'
import MenuIcon from '../../components/MenuIcon.vue'

defineProps<{ to: RouteLocationRaw }>()
</script>

<template>
  <router-link
    :to="to"
    class="more"
  >
    <slot /><MenuIcon
      name="chevron-right"
      :size="14"
    />
  </router-link>
</template>

<style scoped>
.more { flex: none; padding: 0 8px; display: inline-flex; align-items: center; gap: 4px; font-size: 13px; line-height: 28px; font-weight: 500; color: var(--link); text-decoration: none; }
</style>
