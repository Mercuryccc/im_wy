<script setup lang="ts">
/** 分页：v-model:page + total；配合 AdminTable 使用。左边的说明放默认插槽，unit 是量词（人、台、条）。 */
const page = defineModel<number>('page', { required: true })
withDefaults(defineProps<{ pageSize: number; total: number; unit?: string }>(), { unit: '条' })
const emit = defineEmits<{ change: [] }>()
</script>

<template>
  <div class="admin-pagination">
    <p class="page-note">
      <slot />
    </p>
    <span class="page-total">共 {{ total }} {{ unit }} · 每页 {{ pageSize }} {{ unit }}</span>
    <el-pagination
      v-model:current-page="page"
      :page-size="pageSize"
      :total="total"
      layout="prev, pager, next"
      @current-change="emit('change')"
    />
  </div>
</template>

<style scoped>
.admin-pagination { flex: 1; min-width: 0; display: flex; align-items: center; gap: 12px; font-size: 13px; line-height: 20px; color: var(--ink3); font-variant-numeric: tabular-nums; }
.page-note { flex: 1; min-width: 0; margin: 0; display: flex; align-items: center; gap: 8px; font-size: 12px; line-height: 18px; }
.page-total { flex: none; }
.admin-pagination :deep(.el-pagination) { --el-pagination-bg-color: transparent; --el-pagination-button-disabled-bg-color: transparent; --el-pagination-hover-color: var(--ink); --el-pagination-border-radius: var(--r-ctl); gap: 4px; }
.admin-pagination :deep(.el-pager) { gap: 4px; }
.admin-pagination :deep(.el-pager li) { min-width: 32px; font-size: 13px; font-weight: 400; color: var(--ink2); }
.admin-pagination :deep(.el-pager li.is-active) { background: var(--pill); color: var(--on-pill); font-weight: 500; box-shadow: var(--pill-sh); }
</style>
