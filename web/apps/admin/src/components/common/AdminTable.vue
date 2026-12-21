<script setup lang="ts" generic="Row extends Record<string, unknown>">
/**
 * 通用表格（后台框架交付项）：列配置 + 行数据 + 加载/空态。
 * 行操作不用插槽名约定，直接用 el-table-column 的默认插槽写法（见示例页）。
 */
import type { ColumnDef } from './table-types'

withDefaults(
  defineProps<{
    columns: ColumnDef[]
    rows: Row[]
    rowKey?: string
    loading?: boolean
    emptyText?: string
  }>(),
  { rowKey: 'id', loading: false, emptyText: '暂无数据' },
)
</script>

<template>
  <div
    v-loading="loading"
    class="admin-table"
  >
    <el-table
      :data="rows"
      :empty-text="emptyText"
      :row-key="rowKey"
    >
      <el-table-column
        v-for="col in columns"
        :key="col.prop"
        :prop="col.prop"
        :label="col.label"
        :width="col.width"
        :min-width="col.minWidth"
        :fixed="col.fixed"
        :show-overflow-tooltip="col.tooltip ?? true"
      >
        <template
          v-if="col.slot"
          #default="scope"
        >
          <slot
            :name="`cell-${col.prop}`"
            :row="scope.row"
          />
        </template>
      </el-table-column>
      <template
        v-if="$slots.actions"
        #append
      >
        <slot name="actions" />
      </template>
    </el-table>
  </div>
</template>

<style scoped>
.admin-table { width: 100%; }
</style>
