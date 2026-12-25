<script setup lang="ts">
/** 用量明细（计划“按人、部门、能力、模型统计用量”，原型只画了部门和能力）：一行一个人、部门、能力或模型，token 多的在前。 */
import { computed, watch } from 'vue'
import { pageUsage, type UsageGroup } from '../../api/ai'
import WaitNote from '../../components/WaitNote.vue'
import { AdminCard, AdminTable, CursorPagination, SegButtons, useCursorPages, type ColumnDef } from '../../components/common'
import { beijingDay, detailOf, rangeOf, type DetailRow } from './usage'

const props = defineProps<{ month: string; name: string }>()
/** 换了月份还留着原来选的。 */
const group = defineModel<UsageGroup>({ required: true })

const GROUPS = [{ key: 'user', label: '人员' }, { key: 'dept', label: '部门' }, { key: 'feature', label: '能力' }, { key: 'model', label: '模型' }] as const
const LIMIT = 10
const right = { minWidth: 104, align: 'right' as const }
const columns = computed<ColumnDef[]>(() => [
  { prop: 'name', label: GROUPS.find((g) => g.key === group.value)!.label, minWidth: 160 },
  ...(group.value === 'user' ? [{ prop: 'more', label: '部门', minWidth: 128 }] : group.value === 'model' ? [{ prop: 'more', label: '提供方', minWidth: 128 }] : []),
  { prop: 'requests', label: '请求次数', ...right },
  { prop: 'tokens_in', label: '输入 token', ...right },
  { prop: 'tokens_out', label: '输出 token', ...right },
  { prop: 'tokens', label: '合计 token', ...right },
  { prop: 'public_requests', label: '发往公网', ...right },
  ...(group.value === 'user' ? [] : [{ prop: 'users', label: '人数', ...right }]),
  // 上限按人算，能力和模型没有
  ...(group.value === 'user' || group.value === 'dept' ? [{ prop: 'quota_hits', label: '到上限人次', ...right }] : []),
])

const { rows, page, hasNext, loading, failed, first, next, prev } = useCursorPages<DetailRow>(async (cursor) => {
  const by = group.value
  const { items, next_cursor } = await pageUsage(rangeOf(props.month, beijingDay()), by, { limit: LIMIT, cursor })
  return { items: items.map((r) => detailOf(r, by)), next_cursor }
})
watch(group, first, { immediate: true })
/** 换了分法、新的还没取到时，不把原来的放到新的列里。 */
const shown = computed(() => rows.value.filter((r) => r.group === group.value))
</script>

<template>
  <AdminCard
    title="用量明细"
    :sub="`${name} · token 多的在前`"
  >
    <template #head>
      <SegButtons
        v-model="group"
        :options="GROUPS"
        label="按什么统计"
      />
    </template>
    <WaitNote
      v-if="failed && !loading"
      what="用量明细"
      failed
      @retry="first"
    />
    <AdminTable
      v-else
      :columns="columns"
      :rows="shown"
      :loading="loading"
      :empty-text="`${name}还没有人用过 AI`"
    />
    <template #foot>
      <CursorPagination
        :page="page"
        :has-next="hasNext"
        :loading="loading"
        :failed="failed"
        @prev="prev"
        @next="next"
      >
        部门按使用人现在的主部门算；没有请求的不列。
      </CursorPagination>
    </template>
  </AdminCard>
</template>
