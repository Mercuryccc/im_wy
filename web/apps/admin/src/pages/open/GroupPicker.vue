<script setup lang="ts">
/** 选应用可以发消息的群：按群名检索，可以选多个。选项里只放还没选的，原因见 PeoplePicker。 */
import type { OpenGroupOption, OpenGroupRef } from '@im/protocol'
import { computed, ref } from 'vue'
import { searchGroups } from '../../api/open'
import { failResult } from '../../components/common'
import { useHighlight } from '../org/highlight'
import { TOO_LONG, tooLong } from '../org/words'

defineProps<{ label: string }>()
const picked = defineModel<OpenGroupRef[]>({ required: true })

const hits = ref<OpenGroupOption[]>([])
const loading = ref(false)
const long = ref(false)
const { select, clear } = useHighlight()
const options = computed(() => hits.value.filter((h) => !picked.value.some((g) => g.id === h.id)))
/** 下拉框的值带上群名：已保存的群不在选项里也能显示。 */
const values = computed({
  get: () => picked.value.map((g) => ({ ...g, label: g.name || `群 #${g.id}` })),
  set: (v: OpenGroupRef[]) => (picked.value = v.map(({ id, name }) => ({ id, name }))),
})

let seq = 0
async function search(q: string): Promise<void> {
  const mine = ++seq
  hits.value = [] // 检索中按回车不能选到上一次的结果
  long.value = tooLong(q)
  loading.value = !!q.trim() && !long.value
  if (long.value) return
  try {
    const found = q.trim() ? await searchGroups(q.trim()) : []
    if (mine === seq) hits.value = found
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
    placeholder="输入群名，可选多个"
    :aria-label="label"
    :no-data-text="long ? TOO_LONG : hits.length ? '找到的群都已经选了' : '没有找到，换个群名试试'"
    style="width: 100%"
    @change="clear"
    @input="clear"
  >
    <el-option
      v-for="g in options"
      :key="g.id"
      :label="g.name"
      :value="g"
    >
      {{ g.name }}<span class="note">{{ g.member_count }} 人</span>
    </el-option>
  </el-select>
</template>

<style scoped>
.note { margin-left: 8px; font-size: 12px; color: var(--ink3); }
</style>
