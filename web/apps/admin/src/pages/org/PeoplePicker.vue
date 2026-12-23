<script setup lang="ts">
/**
 * 从全单位里找人：输入姓名、拼音、工号或部门检索，可以选多个；已禁用的账号不在通讯录里，不列出来。
 * 选项里只放检索到、还没选的人：已选的混在里面时，按回车会把他去掉，搜不到时也不提示。
 */
import type { UserRef } from '@im/protocol'
import { computed, ref } from 'vue'
import { searchUsers } from '../../api/org'
import { failResult } from '../../components/common'
import { useHighlight } from './highlight'

withDefaults(defineProps<{ label: string; placeholder?: string; max?: number }>(), { placeholder: '输入姓名或工号，可选多人', max: 0 })
const picked = defineModel<UserRef[]>({ required: true })

const loading = ref(false)
const { select, clear } = useHighlight()
let seq = 0

/** 下拉框的值带上名字，已选的人不在选项里也能显示。 */
interface Choice {
  id: number
  label: string
  note?: string
  user?: UserRef
}
/** 检索到的人。每次检索只生成一次：重新生成会打乱方向键的顺序。 */
const hits = ref<Choice[]>([])
const choice = (u: UserRef): Choice => ({ id: u.id, label: u.display_name })
const known = computed(() => new Map([...picked.value, ...hits.value.flatMap((h) => h.user ?? [])].map((u) => [u.id, u])))
const values = computed({ get: () => picked.value.map(choice), set: (v: Choice[]) => (picked.value = v.flatMap((c) => known.value.get(c.id) ?? [])) })
const options = computed(() => hits.value.filter((h) => !picked.value.some((u) => u.id === h.id)))

async function search(q: string): Promise<void> {
  const mine = ++seq
  hits.value = [] // 检索中按回车不能选到上一次的结果
  loading.value = !!q.trim()
  try {
    const found = q.trim() ? await searchUsers(q.trim()) : []
    if (mine !== seq) return
    hits.value = found.filter((h) => h.state !== 'disabled').map((h) => ({ ...choice(h.user), user: h.user, note: [h.username, ...h.depts.map((d) => d.name)].join(' · ') }))
  } catch (e) {
    if (mine === seq) failResult(e)
  } finally {
    if (mine === seq) loading.value = false
  }
}
</script>

<template>
  <el-select
    ref="select"
    v-model="values"
    value-key="id"
    multiple
    filterable
    remote
    :reserve-keyword="false"
    :remote-method="search"
    :loading="loading"
    :multiple-limit="max"
    :placeholder="placeholder"
    :aria-label="label"
    :no-data-text="hits.length ? '找到的人都已经选了' : '没有找到，换个姓名或工号试试'"
    style="width: 100%"
    @change="clear"
    @input="clear"
  >
    <el-option
      v-for="o in options"
      :key="o.id"
      :label="o.label"
      :value="o"
    >
      {{ o.label }}<span class="note">{{ o.note }}</span>
    </el-option>
  </el-select>
</template>

<style scoped>
.note { margin-left: 8px; font-size: 12px; color: var(--ink3); }
</style>
