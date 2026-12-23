<script setup lang="ts">
/** 从全单位里找人：输入姓名、拼音、工号或部门检索，可以选多个；已禁用的账号不在通讯录里，不列出来。 */
import type { AdminUserSearchHit, UserRef } from '@im/protocol'
import { computed, ref } from 'vue'
import { searchUsers } from '../../api/org'
import { failResult } from '../../components/common'

withDefaults(defineProps<{ label: string; placeholder?: string; max?: number }>(), { placeholder: '输入姓名或工号，可选多人', max: 0 })
const picked = defineModel<UserRef[]>({ required: true })

const hits = ref<AdminUserSearchHit[]>([])
const loading = ref(false)
let seq = 0

const known = computed(() => new Map([...picked.value, ...hits.value.map((h) => h.user)].map((u) => [u.id, u])))
const ids = computed({ get: () => picked.value.map((u) => u.id), set: (v: number[]) => (picked.value = v.flatMap((id) => known.value.get(id) ?? [])) })
const options = computed(() => [
  ...hits.value.map((h) => ({ ...h.user, note: [h.username, ...h.depts.map((d) => d.name)].join(' · ') })),
  ...picked.value.filter((u) => !hits.value.some((h) => h.user.id === u.id)).map((u) => ({ ...u, note: '' })),
])

async function search(q: string): Promise<void> {
  const mine = ++seq
  loading.value = !!q.trim()
  try {
    const found = q.trim() ? await searchUsers(q.trim()) : []
    if (mine === seq) hits.value = found.filter((h) => h.state !== 'disabled')
  } catch (e) {
    if (mine === seq) failResult(e)
  } finally {
    if (mine === seq) loading.value = false
  }
}
</script>

<template>
  <el-select
    v-model="ids"
    multiple
    filterable
    remote
    :remote-method="search"
    :loading="loading"
    :multiple-limit="max"
    :placeholder="placeholder"
    :aria-label="label"
    no-data-text="没有找到，换个姓名或工号试试"
    style="width: 100%"
  >
    <el-option
      v-for="o in options"
      :key="o.id"
      :label="o.display_name"
      :value="o.id"
    >
      {{ o.display_name }}<span class="note">{{ o.note }}</span>
    </el-option>
  </el-select>
</template>

<style scoped>
.note { margin-left: 8px; font-size: 12px; color: var(--ink3); }
</style>
