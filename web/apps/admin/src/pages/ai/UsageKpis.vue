<script setup lang="ts">
/** 用量页最上面的四个数字（原型 AdminAIUsage 的 .kpis）。 */
import { computed } from 'vue'
import { getUsage } from '../../api/ai'
import { NoteBar } from '../../components/common'
import { clockOf } from '../../format'
import { usePolling } from '../../usePolling'
import KpiRow from '../overview/KpiRow.vue'
import { num, type Kpi } from '../overview/kpis'
import { beijingDay, limitOf, rangeOf, wan } from './usage'

const props = defineProps<{ month: string; name: string }>()

const { data, failed, load } = usePolling((signal) => getUsage(rangeOf(props.month, beijingDay()), signal), 5 * 60_000)
const items = computed<Kpi[]>(() => {
  const v = data.value
  const none = { value: '—', unit: '', note: failed.value ? '没有取到' : '正在读取…' }
  const share = v?.users_total ? (v.users_used / v.users_total) * 100 : undefined
  return [
    { icon: 'bars', label: `${props.name}用量`, ...(v ? { value: v.tokens < 10_000 ? num(v.tokens) : wan(v.tokens), unit: v.tokens < 10_000 ? 'token' : '万 token', note: `每人每天上限 ${limitOf(v.daily_token_limit)}`, link: { text: '去修改', to: '/ai/models' } } : none) },
    { icon: 'chat', label: '今日请求', ...(v ? { value: num(v.today_requests), unit: '次', note: `截至 ${clockOf(new Date(v.as_of))}` } : none) },
    { icon: 'users', label: `${props.name}用过的人`, ...(v ? { value: num(v.users_used), unit: '人', note: `共 ${num(v.users_total)} 人${share === undefined ? '' : ` · 占 ${Math.min(100, Math.round(share))}%`}`, percent: share } : none) },
    { icon: 'globe', label: '公网模型', ...(v ? { value: v.public_enabled ? '已开启' : '已关闭', unit: '', note: `${props.name} ${num(v.public_requests)} 次`, link: { text: '管控设置', to: '/ai/models' } } : none) },
  ]
})
</script>

<template>
  <NoteBar
    v-if="failed"
    kind="warn"
  >
    {{ data ? `最新的数字没有取到，下面是 ${clockOf(new Date(data.as_of))} 的。` : '用量没有取到。' }}过一会儿会自动再取。
    <template #extra>
      <el-button
        size="small"
        @click="load"
      >
        重试
      </el-button>
    </template>
  </NoteBar>
  <KpiRow :items="items" />
</template>
