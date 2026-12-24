<script setup lang="ts">
/** 正在告警的项目：有告警才显示，放在概览页最上面。恢复以后自己消失，“最近事件”里还能看到。 */
import type { MonitorAlert } from '@im/protocol'
import { AdminCard, StatusTag } from '../../components/common'
import { shortTime } from '../../format'
import { TONES } from './tones'

defineProps<{ alerts: MonitorAlert[] }>()
</script>

<template>
  <AdminCard
    title="正在告警"
    :sub="`${alerts.length} 项`"
    role="alert"
  >
    <ul>
      <li
        v-for="a in alerts"
        :key="a.id"
      >
        <StatusTag v-bind="TONES[a.tone] ?? { text: a.tone }" />
        <span class="text"><b>{{ a.title }}</b><small>{{ a.detail }}</small></span>
        <time>{{ shortTime(a.fired_at) }} 开始</time>
      </li>
    </ul>
  </AdminCard>
</template>

<style scoped>
ul { margin: 0; padding: 0; list-style: none; }
li { padding: 10px 20px; border-bottom: 1px solid var(--hl); display: flex; align-items: flex-start; gap: 12px; }
li:last-child { border-bottom: 0; }
.text { flex: 1; min-width: 0; display: flex; flex-direction: column; }
b { font-size: 14px; line-height: 22px; font-weight: 500; }
small, time { font-size: 13px; line-height: 20px; color: var(--ink3); }
time { flex: none; line-height: 22px; font-variant-numeric: tabular-nums; }
</style>
