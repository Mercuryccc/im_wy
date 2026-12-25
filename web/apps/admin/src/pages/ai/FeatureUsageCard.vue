<script setup lang="ts">
/** 各能力占比（原型 AdminAIUsage）：按请求次数算。 */
import { computed } from 'vue'
import { listUsage } from '../../api/ai'
import WaitNote from '../../components/WaitNote.vue'
import { AdminCard } from '../../components/common'
import { usePolling } from '../../usePolling'
import FootNote from '../open/FootNote.vue'
import { num } from '../overview/kpis'
import BarList from './BarList.vue'
import { beijingDay, featureBars, rangeOf, requestsOf } from './usage'

const props = defineProps<{ month: string; name: string }>()

const { data, failed, load } = usePolling((signal) => listUsage(rangeOf(props.month, beijingDay()), 'feature', signal), 5 * 60_000)
const sub = computed(() => `${props.name}请求次数${data.value ? `，共 ${num(requestsOf(data.value))} 次${failed.value ? ' · 最新的没有取到' : ''}` : ''}`)
</script>

<template>
  <AdminCard
    title="各能力占比"
    :sub="sub"
  >
    <WaitNote
      v-if="!data"
      what="各能力占比"
      :failed="failed"
      @retry="load"
    />
    <BarList
      v-else
      :rows="featureBars(data)"
      :room="128"
    />
    <template #foot>
      <FootNote>按调用模型的次数算，换备选重试的也算一次。</FootNote>
    </template>
  </AdminCard>
</template>
