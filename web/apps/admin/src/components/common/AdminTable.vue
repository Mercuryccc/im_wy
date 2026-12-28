<script setup lang="ts" generic="Row extends object">
/**
 * 通用表格（后台框架交付项）：列配置 + 行数据 + 加载/空态，样子照原型的 .tbl（表头 40、行高 44）。
 * 行操作不用插槽名约定，直接用 el-table-column 的默认插槽写法（见示例页）。
 * currentKey：点一行选中它（发 pick），选中的那行标出来；第一格里要放按钮，键盘也能点。
 * selectable：前面加勾选列，勾选变化发 select；换页、重新查询后勾选清空，看得见的才会被操作到。canSelect 返回 false 的行不能勾选。
 */
import { ref } from 'vue'
import type { TableInstance } from 'element-plus'
import type { ColumnDef } from './table-types'

const props = withDefaults(
  defineProps<{
    columns: ColumnDef[]
    rows: Row[]
    rowKey?: string
    loading?: boolean
    emptyText?: string
    selectable?: boolean
    canSelect?: (row: Row) => boolean
    currentKey?: string | number
  }>(),
  { rowKey: 'id', loading: false, emptyText: '暂无数据', selectable: false, canSelect: () => true, currentKey: undefined },
)
const emit = defineEmits<{ select: [rows: Row[]]; pick: [row: Row] }>()
defineSlots<{ actions?: () => unknown } & { [name: `cell-${string}`]: (scope: { row: Row }) => unknown }>()

const table = ref<TableInstance>()
/** 没有自己画的列，没有值时写“—”，不留空白。 */
const textOf = (_row: Row, _col: unknown, value: unknown): string => (value === undefined || value === null || value === '' ? '—' : String(value))
const rowClass = ({ row }: { row: Row }): string => (props.currentKey !== undefined && row[props.rowKey as keyof Row] === props.currentKey ? 'is-current' : '')
defineExpose({ clearSelection: () => table.value?.clearSelection() })
</script>

<template>
  <div
    v-loading="loading"
    class="admin-table"
  >
    <el-table
      ref="table"
      :data="rows"
      :empty-text="loading ? ' ' : emptyText"
      :row-key="rowKey"
      :class="{ 'is-picking': currentKey !== undefined }"
      :row-class-name="rowClass"
      @row-click="(row: Row) => emit('pick', row)"
      @selection-change="(picked: Row[]) => emit('select', picked)"
    >
      <el-table-column
        v-if="selectable"
        type="selection"
        :selectable="canSelect"
        width="56"
      />
      <el-table-column
        v-for="col in columns"
        :key="col.prop"
        :prop="col.prop"
        :label="col.label"
        :width="col.width"
        :min-width="col.minWidth"
        :align="col.align"
        :fixed="col.fixed"
        :formatter="textOf"
        :show-overflow-tooltip="col.tooltip ?? true"
      >
        <template
          v-if="col.slot"
          #default="scope"
        >
          <!-- el-table 建列时会用空行（$index 为 -1）先渲染一次，那次不能进页面的插槽 -->
          <slot
            v-if="scope.$index >= 0"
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
.admin-table :deep(.el-table) {
  --el-table-bg-color: transparent; --el-table-tr-bg-color: transparent; --el-table-border-color: var(--hl);
  --el-table-header-bg-color: var(--th); --el-table-header-text-color: var(--ink3); --el-table-text-color: var(--ink);
  --el-table-row-hover-bg-color: var(--row-hv); font-size: 14px; line-height: 22px;
}
.admin-table :deep(.el-table__inner-wrapper::before) { display: none; }
.admin-table :deep(.el-table th.el-table__cell) { height: 40px; padding: 0; font-size: 12px; line-height: 18px; font-weight: 500; letter-spacing: .04em; }
.admin-table :deep(.el-table td.el-table__cell) { height: 44px; padding: 0; }
.admin-table :deep(.el-table tbody tr:last-child td.el-table__cell) { border-bottom: 0; }
.admin-table :deep(.is-picking .el-table__row) { cursor: pointer; }
.admin-table :deep(.el-table .is-current > td.el-table__cell) { background: var(--row-sel); }
.admin-table :deep(.el-table .is-current > td.el-table__cell:first-child) { box-shadow: inset 3px 0 0 var(--link); }
/* 固定的操作列盖在横向滚动的内容上面，要有底色；悬停的颜色可能是半透明的，叠在底色上 */
.admin-table :deep(.el-table th.el-table-fixed-column--right) { background: linear-gradient(var(--th), var(--th)), var(--card); }
.admin-table :deep(.el-table td.el-table-fixed-column--right) { background: var(--card); }
.admin-table :deep(.el-table tr:hover > td.el-table-fixed-column--right) { background: linear-gradient(var(--row-hv), var(--row-hv)), var(--card); }
.admin-table :deep(.el-table .cell) { padding: 0 16px; font-variant-numeric: tabular-nums; }
.admin-table :deep(.el-table .el-table__cell:first-child .cell) { padding-left: 20px; }
.admin-table :deep(.el-table .el-table__cell:last-child .cell) { padding-right: 20px; }
.admin-table :deep(.el-table__empty-text) { line-height: 20px; padding: 32px 0; color: var(--ink3); font-size: 13px; }
</style>
