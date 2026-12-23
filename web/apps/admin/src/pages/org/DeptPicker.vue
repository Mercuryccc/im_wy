<script setup lang="ts">
/** 选一个部门：树形下拉、能搜索；不在管理范围内的和 exclude 里的不能选。 */
import { computed } from 'vue'
import type { DeptNode, DeptStore } from './useDepts'

interface Option {
  value: number
  label: string
  disabled: boolean
  children: Option[]
}

const props = withDefaults(defineProps<{ store: DeptStore; exclude?: number[]; placeholder?: string }>(), { exclude: () => [], placeholder: '选择部门' })
const value = defineModel<number | undefined>({ required: true })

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
    :aria-label="placeholder"
    :filter-node-method="filter"
    :render-after-expand="false"
    check-strictly
    default-expand-all
    filterable
    style="width: 100%"
  />
</template>
