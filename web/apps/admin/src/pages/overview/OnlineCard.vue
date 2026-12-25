<script setup lang="ts">
/** 在线人数（原型 AdminOverview）：最近 24 小时每小时最多有几个人在线，图表和数据表两种看法。服务端每 5 分钟记一次。 */
import { computed, ref } from 'vue'
import ColumnChart from '../../components/ColumnChart.vue'
import WaitNote from '../../components/WaitNote.vue'
import type { Column } from '../../components/columns'
import { getOnlineHistory } from '../../api/monitor'
import { AdminCard, AdminTable, SegButtons, type ColumnDef } from '../../components/common'
import { usePolling } from '../../usePolling'
import { useMedia } from '../../useWide'
import { bars, peakIndex, type Bar } from './online'

const VIEWS = [{ key: 'chart', label: '图表', icon: 'bars' }, { key: 'table', label: '数据表', icon: 'grid' }] as const
/** 数据表分几栏：窄时少分几栏，最近的在最后一栏，不能被挤到外面。 */
const [below1680, below1360] = [useMedia('(max-width: 1679px)'), useMedia('(max-width: 1359px)')]
const pairs = computed(() => [0, 1, 2, 3].slice(0, below1360.value ? 2 : below1680.value ? 3 : 4))
const columns = computed<ColumnDef[]>(() => pairs.value.flatMap((k) => [{ prop: `t${k}`, label: '时段', minWidth: 96 }, { prop: `n${k}`, label: '在线人数', minWidth: 88, align: 'right' as const }]))

const { data, failed, load } = usePolling(getOnlineHistory, 5 * 60_000)
const view = ref<'chart' | 'table'>('chart')
const list = computed<Bar[]>(() => bars(data.value ?? []))
const peak = computed(() => peakIndex(list.value))
const last = computed(() => list.value.length - 1)
/** 今天从第几根开始；全在一天里的没有分界。 */
const split = computed(() => list.value.findIndex((b, i) => i > 0 && b.day !== list.value[i - 1]!.day))
const when = (b: Bar): string => `${b.day} ${b.hour} 时`
const say = (b: Bar, i: number): string => `${when(b)}${i === last.value ? '到现在' : ''}最多 ${b.n} 人在线`
const hours = computed<Column[]>(() => list.value.map((b, i) => ({ key: b.at, n: b.n, tick: i % 3 === 0 || i === last.value ? `${b.hour} 时` : '', say: say(b, i) })))
const sub = computed(() => `最近 24 小时 · 按小时统计${peak.value < 0 ? '' : ` · 峰值出现在${when(list.value[peak.value]!)}`}${data.value && failed.value ? ' · 最新的没有取到' : ''}`)
const rows = computed(() => {
  const size = Math.ceil(list.value.length / pairs.value.length)
  return Array.from({ length: size }, (_, r) => Object.fromEntries([['id', r], ...pairs.value.flatMap((k) => {
    const b = list.value[k * size + r]
    return [[`t${k}`, b ? `${b.day} ${b.hour}:00` : ''], [`n${k}`, b?.n ?? '']]
  })]))
})
</script>

<template>
  <AdminCard
    title="在线人数"
    :sub="sub"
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
      what="在线人数"
      :failed="failed"
      @retry="load"
    />
    <AdminTable
      v-else-if="view === 'table'"
      :columns="columns"
      :rows="rows"
    />
    <ColumnChart
      v-else
      :list="hours"
      :strong="[peak, last]"
      :label="`在线人数，${sub}`"
    >
      <template v-if="list.length">
        <span class="day">{{ list[0]!.day }}</span>
        <template v-if="split > 0">
          <i
            class="split"
            :style="{ left: `${(split / list.length) * 100}%` }"
          />
          <span
            class="day"
            :style="{ left: `calc(${(split / list.length) * 100}% + 8px)` }"
          >{{ list[split]!.day }}</span>
        </template>
      </template>
    </ColumnChart>
  </AdminCard>
</template>

<style scoped>
.split { position: absolute; top: 0; bottom: 0; width: 1px; background: var(--fld-ln); }
.day { position: absolute; top: -24px; left: 0; white-space: nowrap; }
</style>
