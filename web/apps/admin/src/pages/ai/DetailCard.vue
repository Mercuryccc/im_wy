<script setup lang="ts">
/** 用量明细（计划“按人、部门、能力、模型统计用量”，原型只画了部门和能力）：一行一个人、部门、能力或模型，token 多的在前。 */
import { computed, watch } from 'vue'
import { pageUsage, type UsageGroup } from '../../api/ai'
import WaitNote from '../../components/WaitNote.vue'
import { AdminCard, AdminTable, CursorPagination, SegButtons, useCursorPages, type ColumnDef } from '../../components/common'
import { clockOf } from '../../format'
import { usePolling } from '../../usePolling'
import { beijingDay, detailOf, rangeOf, type DeptName } from './usage'

const props = defineProps<{ month: string; name: string; deptName: DeptName }>()
/** 换了月份还留着原来选的。 */
const group = defineModel<UsageGroup>({ required: true })

const GROUPS = [{ key: 'user', label: '人员' }, { key: 'dept', label: '部门' }, { key: 'feature', label: '能力' }, { key: 'model', label: '模型' }] as const
const LIMIT = 10
const right = { minWidth: 104, align: 'right' as const }
const columns = computed<ColumnDef[]>(() => [
  { prop: 'name', label: GROUPS.find((g) => g.key === group.value)!.label, minWidth: 160 },
  ...(group.value === 'user' ? [{ prop: 'more', label: '部门', minWidth: 160 }] : group.value === 'model' ? [{ prop: 'more', label: '提供方', minWidth: 128 }] : []),
  { prop: 'requests', label: '请求次数', ...right },
  { prop: 'tokens_in', label: '输入 token', ...right },
  { prop: 'tokens_out', label: '输出 token', ...right },
  { prop: 'tokens', label: '合计 token', ...right },
  { prop: 'public_requests', label: '发往公网', ...right },
  ...(group.value === 'user' ? [] : [{ prop: 'users', label: '人数', ...right }]),
  // 上限按人算，能力和模型没有
  ...(group.value === 'user' || group.value === 'dept' ? [{ prop: 'quota_hits', label: '到上限人次', ...right }] : []),
])

/** 每一行记着是按什么分的、什么时候取到的。 */
async function fetchPage(cursor?: string, signal?: AbortSignal) {
  const by = group.value
  const { items, next_cursor } = await pageUsage(rangeOf(props.month, beijingDay()), by, { limit: LIMIT, cursor }, signal)
  const at = new Date()
  return { items: items.map((r) => ({ ...r, by, at })), next_cursor, by, at }
}
/** 第一页定时换成新的。 */
const { data, failed, load } = usePolling((signal) => fetchPage(undefined, signal), 5 * 60_000)
/** 换了分法，新的还没有取到。 */
const waiting = computed(() => data.value?.by !== group.value)
watch(group, () => void load())

const { rows, page, hasNext, loading, first, next, prev } = useCursorPages(async (cursor) => (cursor ? fetchPage(cursor) : data.value!))
// 翻到后面时不动，回到第一页再换成新的；换了分法的从头看
watch([data, page], ([now], [old]) => {
  if (now && (now.by !== old?.by || (page.value === 1 && !loading.value))) void first()
})
const shown = computed(() => rows.value.filter((r) => r.by === group.value).map((r) => detailOf(r, r.by, props.deptName)))
const sub = computed(() => {
  const at = waiting.value ? undefined : (rows.value[0]?.at ?? data.value?.at)
  return [`${props.name} · token 多的在前`, at && `截至 ${clockOf(at)}`, at && failed.value && '最新的没有取到'].filter(Boolean).join(' · ')
})
</script>

<template>
  <AdminCard
    title="用量明细"
    :sub="sub"
  >
    <template #head>
      <SegButtons
        v-model="group"
        :options="GROUPS"
        label="按什么统计"
      />
    </template>
    <WaitNote
      v-if="waiting"
      what="用量明细"
      :failed="failed"
      @retry="load"
    />
    <AdminTable
      v-else
      :columns="columns"
      :rows="shown"
      :loading="loading"
      :empty-text="`${name}还没有人用过 AI`"
    />
    <template
      v-if="!waiting"
      #foot
    >
      <CursorPagination
        :page="page"
        :has-next="hasNext"
        :loading="loading"
        @prev="prev"
        @next="next"
      >
        {{ group === 'user' || group === 'dept' ? '部门按使用人现在的主部门算，不含下级部门；' : '' }}没有请求的不列。
      </CursorPagination>
    </template>
  </AdminCard>
</template>
