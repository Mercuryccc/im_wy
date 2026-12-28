<script setup lang="ts">
/** 概览与运行监控（原型 AdminOverview；接口 docs/api/http/monitor.md「运行概览」、ai.md「模型服务指标」）。只有系统管理员能看；不显示聊天内容。 */
import { computed, ref } from 'vue'
import { getOverview } from '../../api/monitor'
import { AdminPage, NoteBar } from '../../components/common'
import MenuIcon from '../../components/MenuIcon.vue'
import { shortTime } from '../../format'
import { usePolling } from '../../usePolling'
import LoadCard from '../ai/LoadCard.vue'
import AlertCard from './AlertCard.vue'
import ClusterCard from './ClusterCard.vue'
import DeadDialog from './DeadDialog.vue'
import EventsCard from './EventsCard.vue'
import KpiRow from './KpiRow.vue'
import { kpis } from './kpis'
import OnlineCard from './OnlineCard.vue'
import QueueCard from './QueueCard.vue'
import ServiceCard from './ServiceCard.vue'
import TodoCard from './TodoCard.vue'

const { data: overview, failed, load } = usePolling(getOverview, 30_000)
const updated = computed(() => shortTime(overview.value?.generated_at).replace('今天 ', ''))
const labels = computed(() => Object.fromEntries(overview.value?.queues.map((q) => [q.name, q.label]) ?? []))
const dead = ref(false)
</script>

<template>
  <AdminPage
    title="概览与运行监控"
    desc="服务器、存储和在线情况一览。管理后台里看不到聊天内容。"
  >
    <template #actions>
      <span class="updated"><MenuIcon
        name="refresh"
        :size="14"
      />数据每 30 秒刷新{{ overview ? ` · ${updated} 更新` : '' }}</span>
    </template>
    <NoteBar
      v-if="failed"
      kind="warn"
    >
      {{ overview ? `最新的数据没有取到，下面是 ${updated} 的。` : '数据没有取到。' }}过一会儿会自动再取。
      <template #extra>
        <el-button
          size="small"
          @click="load"
        >
          重试
        </el-button>
      </template>
    </NoteBar>
    <p
      v-if="!overview && !failed"
      class="wait"
    >
      正在读取…
    </p>
    <template v-if="overview">
      <AlertCard
        v-if="overview.alerts.length"
        :alerts="overview.alerts"
      />
      <KpiRow :items="kpis(overview)" />
      <div class="pair">
        <OnlineCard />
        <ClusterCard :cluster="overview.cluster" />
      </div>
      <div class="pair">
        <EventsCard />
        <TodoCard
          :todos="overview.todos"
          @dead="dead = true"
        />
      </div>
      <div class="pair">
        <QueueCard
          :overview="overview"
          @dead="dead = true"
        />
        <ServiceCard :overview="overview" />
      </div>
      <LoadCard home />
      <DeadDialog
        v-model="dead"
        :labels="labels"
        @changed="load"
      />
    </template>
  </AdminPage>
</template>

<style scoped>
.updated { display: inline-flex; align-items: center; gap: 6px; font-size: 13px; line-height: 20px; color: var(--ink3); font-variant-numeric: tabular-nums; }
.wait { margin: 0; font-size: 13px; line-height: 20px; color: var(--ink3); }
.pair { display: grid; grid-template-columns: minmax(0, 1fr) 560px; gap: 24px; }
@media (max-width: 1679px) {
  .pair { grid-template-columns: minmax(0, 1fr) 400px; }
}
</style>
