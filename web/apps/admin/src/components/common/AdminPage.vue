<script setup lang="ts">
/** 页面骨架：标题 + 说明 + 右侧操作区 + 内容。所有后台页面用它开头。 */
defineProps<{ title: string; desc?: string }>()
</script>

<template>
  <section class="admin-page">
    <header class="admin-page-head">
      <div>
        <h1 class="admin-page-title">
          {{ title }}
        </h1>
        <p
          v-if="desc"
          class="admin-page-desc"
        >
          {{ desc }}
        </p>
      </div>
      <div class="admin-page-actions">
        <slot name="actions" />
      </div>
    </header>
    <slot />
  </section>
</template>

<style scoped>
.admin-page { padding: 32px; display: flex; flex-direction: column; gap: var(--s4); }
.admin-page-head { display: flex; align-items: flex-start; justify-content: space-between; gap: var(--s4); }
.admin-page-title { margin: 0; font-size: 18px; }
.admin-page-desc { margin: 4px 0 0; color: var(--ink3); font-size: 13px; }
.admin-page-actions { display: flex; gap: var(--s2); align-items: center; }
@media (min-width: 2400px) {
  .admin-page { padding: 40px; }
}
</style>
