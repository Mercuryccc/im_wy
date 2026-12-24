<script setup lang="ts" generic="V extends number | number[] | undefined">
/**
 * 选一个部门（传 multiple 时选多个）：树形下拉、能搜索；不在管理范围内的和 exclude 里的不能选。
 * known 是已经知道名称的部门：部门树里没有它们时补在最后，不然选中的只能显示成 ID。
 */
import { computed } from 'vue'
import { useHighlight } from './highlight'
import type { DeptNode, DeptStore } from './useDepts'

interface Option {
  value: number
  label: string
  disabled: boolean
  children: Option[]
}

const props = withDefaults(defineProps<{ store: DeptStore; exclude?: number[]; placeholder?: string; label?: string; multiple?: boolean; known?: Array<{ id: number; name: string }> }>(), { exclude: () => [], placeholder: '选择部门', label: '', multiple: false, known: () => [] })
const value = defineModel<V>({ required: true })
const { select, clear } = useHighlight()

const options = computed(() => {
  const toOption = (n: DeptNode): Option => ({ value: n.id, label: n.name, disabled: !n.managed || props.exclude.includes(n.id), children: n.children.map(toOption) })
  const missing = props.known.filter((d) => !props.store.byId.value.has(d.id))
  return [...props.store.tree.value.map(toOption), ...missing.map((d) => ({ value: d.id, label: d.name, disabled: false, children: [] }))]
})
/** 按了方向键，焦点会进到部门树里，组件在那里不认回车：选中焦点所在的部门；原来的高亮去掉，免得看着像有两个。 */
function onKey(e: KeyboardEvent): void {
  const node = e.target as HTMLElement
  if (!node.classList.contains('el-tree-node')) return
  void clear()
  if (e.key !== 'Enter') return
  e.preventDefault()
  node.click()
}
const filter = (q: string, data: Partial<Option>): boolean => (data.label ?? '').toLowerCase().includes(q.trim().toLowerCase())
</script>

<template>
  <el-tree-select
    ref="select"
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
    @change="clear"
    @input="clear"
    @compositionend="clear"
    @keydown="onKey"
    @visible-change="(on: boolean) => on && multiple && clear()"
  />
</template>
