<script setup lang="ts">
/** 各部门用量（原型 AdminAIUsage）：按使用人现在的主部门算；图表只画用得最多的几个，表格里是全部。 */
import { computed, ref } from 'vue'
import { listUsage } from '../../api/ai'
import WaitNote from '../../components/WaitNote.vue'
import { AdminCard, AdminTable, SegButtons, type ColumnDef } from '../../components/common'
import { usePolling } from '../../usePolling'
import FootNote from '../open/FootNote.vue'
import { num } from '../overview/kpis'
import BarList from './BarList.vue'
import { beijingDay, deptBars, hitsOf, rangeOf, wan, type DeptName } from './usage'

const props = defineProps<{ month: string; name: string; deptName: DeptName }>()

const VIEWS = [{ key: 'chart', label: '图表', icon: 'bars' }, { key: 'table', label: '表格', icon: 'grid' }] as const
const COLUMNS: ColumnDef[] = [
  { prop: 'dept', label: '部门', minWidth: 144 },
  { prop: 'tokens', label: '万 token', minWidth: 88, align: 'right' },
  { prop: 'requests', label: '请求次数', minWidth: 88, align: 'right' },
  { prop: 'users', label: '人数', minWidth: 72, align: 'right' },
  { prop: 'hits', label: '到上限人次', minWidth: 104, align: 'right' },
]
const view = ref<'chart' | 'table'>('chart')
const { data, failed, load } = usePolling((signal) => listUsage(rangeOf(props.month, beijingDay()), 'dept', signal), 5 * 60_000)
const rows = computed(() => (data.value ?? []).map((r) => ({ id: r.dept!.id, dept: props.deptName(r.dept!), tokens: wan(r.tokens), requests: num(r.requests), users: num(r.users ?? 0), hits: num(r.quota_hits) })))
const hits = computed(() => hitsOf(data.value ?? []))
</script>

<template>
  <AdminCard
    title="各部门用量"
    :sub="`${name} · 单位：万 token${data && failed ? ' · 最新的没有取到' : ''}`"
  >
    <template #head>
      <SegButtons
        v-model="view"
        :options="VIEWS"
        label="显示方式"
      />
    </template>
    <WaitNote
      v-if="!data"
      what="各部门用量"
      :failed="failed"
      @retry="load"
    />
    <p
      v-else-if="!rows.length"
      class="none"
    >
      {{ name }}还没有人用过 AI
    </p>
    <BarList
      v-else-if="view === 'chart'"
      :rows="deptBars(data, deptName)"
      :room="72"
    />
    <div
      v-else
      class="scroll"
      tabindex="0"
      role="region"
      aria-label="各部门用量，表格"
    >
      <AdminTable
        :columns="COLUMNS"
        :rows="rows"
      />
    </div>
    <template
      v-if="data"
      #foot
    >
      <FootNote>按使用人现在的主部门算，不含下级部门。{{ hits ? `${name}有 ${num(hits)} 人次用到每日上限，用完后当天不能再用 AI。` : `${name}没有人用到每日上限。` }}</FootNote>
    </template>
  </AdminCard>
</template>

<style scoped>
.none { min-height: 304px; margin: 0; display: flex; align-items: center; justify-content: center; font-size: 13px; line-height: 20px; color: var(--ink3); }
.scroll { height: 304px; overflow: auto; }
</style>
