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
.admin-page { padding: 32px; display: flex; flex-direction: column; gap: 24px; }
.admin-page-head { display: flex; align-items: flex-end; justify-content: space-between; gap: 24px; }
.admin-page-title { margin: 0; font-size: 22px; line-height: 30px; font-weight: 700; letter-spacing: .02em; }
.admin-page-desc { margin: 4px 0 0; color: var(--ink3); font-size: 13px; line-height: 20px; }
.admin-page-actions { flex: none; display: flex; gap: var(--s2); align-items: center; }
@media (min-width: 2400px) {
  .admin-page { padding: 40px; }
}
</style>
