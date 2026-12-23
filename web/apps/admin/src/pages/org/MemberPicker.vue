<script setup lang="ts">
/** 从一个部门的直属人员里选几个人（部门领导、部门管理员）：账号正常的才能选，按选的先后排列。 */
import type { UserRef } from '@im/protocol'
import { ref, watch } from 'vue'
import { listUsers } from '../../api/org'
import { failResult } from '../../components/common'

const props = defineProps<{ deptId: number; picked: UserRef[]; placeholder?: string }>()
const ids = defineModel<number[]>({ required: true })

const options = ref<Array<{ id: number; label: string }>>([])
const loading = ref(false)

let latest = 0
async function search(q: string): Promise<void> {
  const seq = ++latest
  loading.value = true
  try {
    const { items } = await listUsers({ dept_id: props.deptId, direct_only: true, q: q.trim() || undefined, page_size: 100 })
    if (seq !== latest) return // 又输入了别的字，旧的结果不要
    const usable = items.filter((u) => u.state !== 'disabled').map((u) => ({ id: u.id, label: `${u.display_name}（${u.username}）` }))
    // 已经选中的人总要在选项里，不然只显示编号
    const kept = [...options.value, ...props.picked.map((p) => ({ id: p.id, label: p.display_name }))]
    options.value = [...usable, ...kept.filter((o, i) => ids.value.includes(o.id) && !usable.some((u) => u.id === o.id) && kept.findIndex((k) => k.id === o.id) === i)]
  } catch (e) {
    if (seq === latest) failResult(e)
  } finally {
    if (seq === latest) loading.value = false
  }
}
watch([() => props.deptId, () => props.picked], () => void search(''), { immediate: true })
</script>

<template>
  <el-select
    v-model="ids"
    multiple
    filterable
    remote
    :remote-method="search"
    :loading="loading"
    :placeholder="placeholder ?? '选择本部门的直属人员'"
    :aria-label="placeholder ?? '选择本部门的直属人员'"
    no-data-text="本部门没有可选的直属人员"
    style="width: 100%"
  >
    <el-option
      v-for="o in options"
      :key="o.id"
      :label="o.label"
      :value="o.id"
    />
  </el-select>
</template>
