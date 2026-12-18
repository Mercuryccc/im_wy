<script setup lang="ts">
/** 分页：v-model:page + total；配合 AdminTable 使用。 */
const page = defineModel<number>('page', { required: true })
defineProps<{ pageSize: number; total: number }>()
const emit = defineEmits<{ change: [] }>()
</script>

<template>
  <div class="admin-pagination">
    <el-pagination
      v-model:current-page="page"
      :page-size="pageSize"
      :total="total"
      layout="total, prev, pager, next"
      background
      @current-change="emit('change')"
    />
  </div>
</template>

<style scoped>
.admin-pagination { display: flex; justify-content: flex-end; padding-top: var(--s3); }
</style>
