<script setup lang="ts">
/** 近 7 天请求（原型 AdminAIUsage）：每天调用模型的次数，不跟着统计周期变。 */
import { computed } from 'vue'
import { listUsageDays } from '../../api/ai'
import ColumnChart from '../../components/ColumnChart.vue'
import WaitNote from '../../components/WaitNote.vue'
import type { Column } from '../../components/columns'
import { AdminCard } from '../../components/common'
import { clockOf } from '../../format'
import { usePolling } from '../../usePolling'
import FootNote from '../open/FootNote.vue'
import { num } from '../overview/kpis'
import { beijingDay, daysBefore } from './usage'

const { data, failed, at, load } = usePolling(async (signal) => {
  const today = beijingDay()
  return { today, days: await listUsageDays({ from: daysBefore(today, 6), to: today }, signal) }
}, 5 * 60_000)

const list = computed<Column[]>(() => (data.value?.days ?? []).map((d) => {
  const [, m, day] = d.date.split('-').map(Number)
  const isToday = d.date === data.value!.today
  return { key: d.date, n: d.requests, tick: isToday ? '今天' : `${day} 日`, say: `${isToday ? '今天到现在' : `${m} 月 ${day} 日`}请求 ${num(d.requests)} 次` }
}))
/** 最多的那天，一样多的取最近的；都没有时是 -1。 */
const peak = computed(() => list.value.reduce((best, c, i) => (c.n && c.n >= (list.value[best]?.n ?? 0) ? i : best), -1))
const sub = computed(() => (data.value ? `今天截至 ${clockOf(new Date(at.value!))}${failed.value ? ' · 最新的没有取到' : ''}` : ''))
</script>

<template>
  <AdminCard
    title="近 7 天请求"
    :sub="sub"
  >
    <WaitNote
      v-if="!data"
      what="近 7 天请求"
      :failed="failed"
      @retry="load"
    />
    <ColumnChart
      v-else
      :list="list"
      :strong="[peak, list.length - 1]"
      label="近 7 天请求"
    />
    <template #foot>
      <FootNote>{{ data ? `7 天一共 ${num(list.reduce((all, c) => all + c.n, 0))} 次。` : '' }}固定看最近 7 天，不跟着统计周期变。</FootNote>
    </template>
  </AdminCard>
</template>
