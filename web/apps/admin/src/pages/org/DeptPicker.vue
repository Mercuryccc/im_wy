<script setup lang="ts" generic="V extends number | number[] | undefined">
/** 选一个部门（传 multiple 时选多个）：树形下拉、能搜索；不在管理范围内的和 exclude 里的不能选。 */
import { computed } from 'vue'
import type { DeptNode, DeptStore } from './useDepts'

interface Option {
  value: number
  label: string
  disabled: boolean
  children: Option[]
}

const props = withDefaults(defineProps<{ store: DeptStore; exclude?: number[]; placeholder?: string; label?: string; multiple?: boolean }>(), { exclude: () => [], placeholder: '选择部门', label: '', multiple: false })
const value = defineModel<V>({ required: true })

const options = computed(() => {
  const toOption = (n: DeptNode): Option => ({ value: n.id, label: n.name, disabled: !n.managed || props.exclude.includes(n.id), children: n.children.map(toOption) })
  return props.store.tree.value.map(toOption)
})
const filter = (q: string, data: Partial<Option>): boolean => (data.label ?? '').toLowerCase().includes(q.trim().toLowerCase())
</script>

<template>
  <el-tree-select
    v-model="value"
    :data="options"
    :placeholder="placeholder"
    :aria-label="label || placeholder"
    :multiple="multiple"
    :filter-node-method="filter"
    :render-after-expand="false"
    check-strictly
    default-expand-all
    filterable
    style="width: 100%"
  />
</template>
