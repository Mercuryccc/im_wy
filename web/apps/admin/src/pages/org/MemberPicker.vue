<script setup lang="ts">
/** 从一个部门的直属人员里选几个人（部门领导、部门管理员）：账号正常的才能选，按选的先后排列；已选的不再列出来，原因见 PeoplePicker。 */
import type { UserRef } from '@im/protocol'
import { computed, ref, watch } from 'vue'
import { listUsers } from '../../api/org'
import { failResult } from '../../components/common'
import { useHighlight } from './highlight'
import { TOO_LONG, tooLong } from './words'

const props = defineProps<{ deptId: number; picked: UserRef[]; placeholder?: string }>()
const ids = defineModel<number[]>({ required: true })

interface Choice {
  id: number
  label: string
}
const found = ref<Choice[]>([])
const labels = ref(new Map<number, string>())
const loading = ref(false)
const long = ref(false)
const { select, clear } = useHighlight()

const labelOf = (id: number): string => labels.value.get(id) ?? props.picked.find((p) => p.id === id)?.display_name ?? `人员 ${id}`
const values = computed({ get: () => ids.value.map((id) => ({ id, label: labelOf(id) })), set: (v: Choice[]) => (ids.value = v.map((c) => c.id)) })
const options = computed(() => found.value.filter((o) => !ids.value.includes(o.id)))

let latest = 0
async function search(q: string): Promise<void> {
  const seq = ++latest
  found.value = []
  long.value = tooLong(q)
  loading.value = !long.value
  if (long.value) return
  try {
    const { items } = await listUsers({ dept_id: props.deptId, direct_only: true, q: q.trim() || undefined, page_size: 100 })
    if (seq !== latest) return // 又输入了别的字，旧的结果不要
    found.value = items.filter((u) => u.state !== 'disabled').map((u) => ({ id: u.id, label: `${u.display_name}（${u.username}）` }))
    for (const o of found.value) labels.value.set(o.id, o.label)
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
    ref="select"
    v-model="values"
    value-key="id"
    multiple
    filterable
    remote
    :remote-method="search"
    :loading="loading"
    :placeholder="placeholder ?? '选择本部门的直属人员'"
    :aria-label="placeholder ?? '选择本部门的直属人员'"
    :no-data-text="long ? TOO_LONG : '没有可选的直属人员'"
    style="width: 100%"
    @change="clear"
    @input="clear"
  >
    <el-option
      v-for="o in options"
      :key="o.id"
      :label="o.label"
      :value="o"
    />
  </el-select>
</template>
