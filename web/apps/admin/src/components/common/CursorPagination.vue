<script setup lang="ts">
/** 游标翻页的底栏：上一页、下一页，没有总数。配合 useCursorPages 使用；左边的说明放默认插槽，第一页没取到时传 failed，只留说明。 */
defineProps<{ page: number; hasNext: boolean; loading?: boolean; failed?: boolean }>()
const emit = defineEmits<{ prev: []; next: [] }>()
</script>

<template>
  <div class="cursor-pagination">
    <p class="page-note">
      <slot />
    </p>
    <template v-if="!failed">
      <span aria-live="polite">第 {{ page }} 页{{ !hasNext && page > 1 ? '，没有更多了' : '' }}</span>
      <span class="page-steps">
        <el-button
          :disabled="loading || page === 1"
          @click="emit('prev')"
        >
          上一页
        </el-button>
        <el-button
          :disabled="loading || !hasNext"
          @click="emit('next')"
        >
          下一页
        </el-button>
      </span>
    </template>
  </div>
</template>

<style scoped>
.cursor-pagination { flex: 1; min-width: 0; display: flex; align-items: center; gap: 12px; font-size: 13px; line-height: 20px; color: var(--ink3); font-variant-numeric: tabular-nums; }
.cursor-pagination > * { flex: none; }
.cursor-pagination > .page-note { flex: 1; min-width: 0; margin: 0; display: flex; align-items: center; gap: 8px; font-size: 12px; line-height: 18px; }
.page-steps { display: flex; gap: 8px; }
.page-steps > .el-button + .el-button { margin-left: 0; }
</style>
