<script setup lang="ts">
/** 最近事件（原型 AdminOverview）：告警开始和恢复、备份、集群变化、定时任务、运维操作，最近 7 天。 */
import { computed, ref } from 'vue'
import { EVENTS_MAX, listEvents } from '../../api/monitor'
import { AdminCard, StatusTag } from '../../components/common'
import MenuIcon from '../../components/MenuIcon.vue'
import { fullTime, shortTime } from '../../format'
import { usePolling } from '../../usePolling'
import RulesDialog from './RulesDialog.vue'
import { TONES } from './tones'

const { data, failed } = usePolling(listEvents, 30_000)
const sub = computed(() => {
  if (!data.value) return ''
  const n = data.value.length
  return `近 7 天 · ${n < EVENTS_MAX ? `${n} 条` : `只显示最近 ${n} 条`}${failed.value ? ' · 最新的没有取到' : ''}`
})
const rules = ref(false)
</script>

<template>
  <AdminCard
    title="最近事件"
    :sub="sub"
  >
    <template #head>
      <el-button
        link
        type="primary"
        @click="rules = true"
      >
        <MenuIcon
          name="bell"
          :size="16"
        />告警规则
      </el-button>
    </template>
    <p
      v-if="!data?.length"
      class="empty"
    >
      {{ data ? '近 7 天没有事件' : failed ? '最近事件没有取到，过一会儿会自动再取' : '正在读取…' }}
    </p>
    <!-- 条数多时在卡片里滚动，用键盘也能滚 -->
    <ul
      v-else
      tabindex="0"
      aria-label="最近事件"
    >
      <li
        v-for="(e, i) in data"
        :key="`${e.at}${i}`"
      >
        <StatusTag v-bind="TONES[e.tone] ?? { text: e.tone }" />
        <span
          class="text"
          :title="[e.title, e.detail].filter(Boolean).join('：')"
        >{{ e.title }}<small v-if="e.detail">{{ e.detail }}</small></span>
        <time :title="fullTime(e.at)">{{ shortTime(e.at) }}</time>
      </li>
    </ul>
    <template #foot>
      <p class="tip">
        <MenuIcon
          name="info"
          :size="16"
        />数据盘超过 80%、备份失败、失去冗余、证书 30 天内到期等情况，会在这一页提醒，并发消息给系统管理员。
      </p>
    </template>
    <RulesDialog v-model="rules" />
  </AdminCard>
</template>

<style scoped>
.empty { margin: 0; padding: 32px 20px; font-size: 13px; line-height: 20px; color: var(--ink3); text-align: center; }
ul { max-height: 312px; margin: 0; padding: 0; list-style: none; overflow-y: auto; }
li { height: 52px; padding: 0 20px; border-bottom: 1px solid var(--hl); display: grid; grid-template-columns: 72px minmax(0, 1fr) auto; align-items: center; gap: 12px; font-size: 14px; line-height: 22px; }
li:last-child { border-bottom: 0; }
li > :first-child { justify-self: start; }
.text { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
small { margin-left: 12px; font-size: 13px; color: var(--ink3); }
time { font-size: 13px; line-height: 20px; color: var(--ink3); white-space: nowrap; font-variant-numeric: tabular-nums; }
.tip { min-width: 0; margin: 0; display: flex; align-items: center; gap: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); }
</style>
