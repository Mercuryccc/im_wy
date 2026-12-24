<script setup lang="ts">
/** 在线人数（原型 AdminOverview）：最近 24 小时每小时最多有几个人在线，图表和数据表两种看法。服务端每 5 分钟记一次。 */
import { computed, ref } from 'vue'
import { getOnlineHistory } from '../../api/monitor'
import { AdminCard, AdminTable, SegButtons, type ColumnDef } from '../../components/common'
import { usePolling } from '../../usePolling'
import { useMedia } from '../../useWide'
import { bars, peakIndex, ticks, type Bar } from './online'

const VIEWS = [{ key: 'chart', label: '图表', icon: 'bars' }, { key: 'table', label: '数据表', icon: 'grid' }] as const
/** 数据表分几栏：窄时少分几栏，最近的在最后一栏，不能被挤到外面。 */
const [below1680, below1360] = [useMedia('(max-width: 1679px)'), useMedia('(max-width: 1359px)')]
const pairs = computed(() => [0, 1, 2, 3].slice(0, below1360.value ? 2 : below1680.value ? 3 : 4))
const columns = computed<ColumnDef[]>(() => pairs.value.flatMap((k) => [{ prop: `t${k}`, label: '时段', minWidth: 96 }, { prop: `n${k}`, label: '在线人数', minWidth: 88, align: 'right' as const }]))

const { data, failed, load } = usePolling(getOnlineHistory, 5 * 60_000)
const view = ref<'chart' | 'table'>('chart')
const list = computed<Bar[]>(() => bars(data.value ?? []))
const scale = computed(() => ticks(Math.max(0, ...list.value.map((b) => b.n))))
const peak = computed(() => peakIndex(list.value))
const last = computed(() => list.value.length - 1)
/** 今天从第几根开始；全在一天里的没有分界。 */
const split = computed(() => list.value.findIndex((b, i) => i > 0 && b.day !== list.value[i - 1]!.day))
const when = (b: Bar): string => `${b.day} ${b.hour} 时`
const say = (b: Bar, i: number): string => `${when(b)}${i === last.value ? '到现在' : ''}最多 ${b.n} 人在线`
const sub = computed(() => `最近 24 小时 · 按小时统计${peak.value < 0 ? '' : ` · 峰值出现在${when(list.value[peak.value]!)}`}${data.value && failed.value ? ' · 最新的没有取到' : ''}`)
const rows = computed(() => {
  const size = Math.ceil(list.value.length / pairs.value.length)
  return Array.from({ length: size }, (_, r) => Object.fromEntries([['id', r], ...pairs.value.flatMap((k) => {
    const b = list.value[k * size + r]
    return [[`t${k}`, b ? `${b.day} ${b.hour}:00` : ''], [`n${k}`, b?.n ?? '']]
  })]))
})

/** 只有一根能用 Tab 选到，左右方向键换到旁边的。 */
const picked = ref<number>()
const box = ref<HTMLElement>()
function move(step: number): void {
  const to = Math.min(last.value, Math.max(0, (picked.value ?? last.value) + step))
  box.value?.querySelectorAll('button')[to]?.focus()
}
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
    <p
      v-if="!data"
      class="empty"
    >
      {{ failed ? '在线人数没有取到。' : '正在读取…' }}<el-button
        v-if="failed"
        @click="load"
      >
        重试
      </el-button>
    </p>
    <AdminTable
      v-else-if="view === 'table'"
      :columns="columns"
      :rows="rows"
    />
    <div
      v-else
      class="chart"
    >
      <div
        class="axis-y"
        aria-hidden="true"
      >
        <span
          v-for="(t, i) in scale"
          :key="t"
          :style="{ bottom: `${i * 25}%` }"
        >{{ t }}</span>
      </div>
      <div class="plot">
        <i
          v-for="k in 4"
          :key="k"
          class="line"
          :style="{ bottom: `${k * 25}%` }"
        />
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
        <div
          ref="box"
          class="bars"
          role="group"
          :aria-label="`在线人数，${sub}`"
          @keydown.left.prevent="move(-1)"
          @keydown.right.prevent="move(1)"
        >
          <button
            v-for="(b, i) in list"
            :key="b.at"
            type="button"
            :class="{ strong: i === peak || i === last, left: i < 2, right: i > last - 2, on: picked === i }"
            :tabindex="i === (picked ?? last) ? 0 : -1"
            :aria-label="say(b, i)"
            @focus="picked = i"
            @blur="picked = undefined"
          >
            <i :style="{ height: `${b.height}%` }" /><em
              v-if="i === peak || i === last"
              :style="{ bottom: `calc(${b.height}% + 4px)` }"
            >{{ b.n }}</em><span class="tip">{{ say(b, i) }}</span>
          </button>
        </div>
      </div>
      <div
        class="axis-x"
        aria-hidden="true"
      >
        <template
          v-for="(b, i) in list"
          :key="b.at"
        >
          <span
            v-if="i % 3 === 0 || i === last"
            :style="{ left: `${((i + 0.5) / list.length) * 100}%` }"
          >{{ b.hour }} 时</span>
        </template>
      </div>
    </div>
  </AdminCard>
</template>

<style scoped>
.empty { min-height: 304px; margin: 0; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 12px; font-size: 13px; line-height: 20px; color: var(--ink3); }
.chart { height: 100%; min-height: 304px; padding: 36px 20px 12px 8px; box-sizing: border-box; display: grid; grid-template: minmax(0, 1fr) 28px / 40px minmax(0, 1fr); font-size: 12px; line-height: 18px; color: var(--ink3); font-variant-numeric: tabular-nums; }
.axis-y, .plot, .axis-x { position: relative; }
.axis-y span { position: absolute; right: 12px; transform: translateY(50%); }
.axis-x { grid-column: 2; }
.axis-x span { position: absolute; top: 6px; transform: translateX(-50%); white-space: nowrap; }
.plot { border-bottom: 1px solid var(--fld-ln); }
.line { position: absolute; left: 0; right: 0; height: 1px; background: var(--hl); }
.split { position: absolute; top: 0; bottom: 0; width: 1px; background: var(--fld-ln); }
.day { position: absolute; top: -24px; left: 0; white-space: nowrap; }
.bars { position: absolute; inset: 0; display: flex; }
.bars button { position: relative; flex: 1 1 0; min-width: 0; height: 100%; padding: 0; border: 0; border-radius: var(--r-ctl-sm) var(--r-ctl-sm) 0 0; background: none; display: flex; align-items: flex-end; justify-content: center; font: inherit; color: var(--ink); }
.bars i { display: block; width: 24px; max-width: calc(100% - 8px); border-radius: 4px 4px 0 0; background: var(--ink3); }
.bars .strong i { background: var(--ink); }
.bars button:hover, .bars .on { background: var(--hv); }
.bars em { position: absolute; left: 50%; transform: translateX(-50%); font-style: normal; font-weight: 500; }
.tip { position: absolute; top: 4px; left: 50%; z-index: 2; display: none; transform: translateX(-50%); padding: 4px 8px; border-radius: var(--r-sm); background: var(--tip); color: var(--on-tip); box-shadow: var(--pop-sh); white-space: nowrap; }
.left .tip { left: 0; transform: none; }
.right .tip { left: auto; right: 0; transform: none; }
.bars button:hover .tip, .bars .on .tip { display: block; }
.bars button:hover em, .bars .on em { visibility: hidden; }
</style>
