<script setup lang="ts">
/**
 * 筛选栏：筛选控件放默认插槽，点“查询”发 submit；“重置”发 reset。
 * 查询条件状态由页面自管（见示例页与后台页面写法.md）。
 * 每次查询都会写操作日志、有频率限制的，查询途中传 loading，“查询”和“重置”都点不了，免得连点几次。
 */
withDefaults(defineProps<{ loading?: boolean }>(), { loading: false })
const emit = defineEmits<{ submit: []; reset: [] }>()
</script>

<template>
  <div class="filter-bar">
    <div class="filter-fields">
      <slot />
    </div>
    <div class="filter-actions">
      <el-button
        type="primary"
        :loading="loading"
        @click="emit('submit')"
      >
        查询
      </el-button>
      <el-button
        :disabled="loading"
        @click="emit('reset')"
      >
        重置
      </el-button>
    </div>
  </div>
</template>

<style scoped>
.filter-bar {
  display: flex; align-items: flex-end; justify-content: space-between; gap: var(--s4);
  background: var(--card); border: 1px solid var(--card-ln); border-radius: var(--r-card);
  padding: var(--s3) var(--s4); box-shadow: var(--card-sh);
}
.filter-fields { display: flex; flex-wrap: wrap; gap: var(--s3); align-items: flex-end; }
.filter-actions { flex: none; display: flex; gap: var(--s2); }
</style>
