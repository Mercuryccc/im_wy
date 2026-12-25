<script setup lang="ts">
/** 模型服务（原型 AdminAIUsage 的“AI 服务器”，改成各提供方的指标）：现在用了几个并发、排队多少，最近 15 分钟快不快、失败多不多。 */
import { getMetrics } from '../../api/ai'
import WaitNote from '../../components/WaitNote.vue'
import { AdminCard, StatusTag } from '../../components/common'
import { usePolling } from '../../usePolling'
import FootNote from '../open/FootNote.vue'
import MoreLink from '../open/MoreLink.vue'
import { num } from '../overview/kpis'
import { failRate, noteOf, overall, seconds, stateOf, usable } from './metrics'
import { KINDS } from './providers'

const { data, failed, load } = usePolling(getMetrics, 30_000)
</script>

<template>
  <AdminCard
    class="load"
    title="模型服务"
    :sub="data && failed ? '最新的没有取到' : ''"
  >
    <template
      v-if="data"
      #head
    >
      <StatusTag v-bind="overall(data)" />
    </template>
    <WaitNote
      v-if="!data"
      what="模型服务的指标"
      :failed="failed"
      @retry="load"
    />
    <div
      v-else
      class="body"
    >
      <p
        v-if="!data.providers.length"
        class="none"
      >
        还没有添加模型提供方<MoreLink to="/ai/models">
          去添加
        </MoreLink>
      </p>
      <ul v-else>
        <li
          v-for="p in data.providers"
          :key="p.id"
        >
          <span class="line"><b :title="p.name">{{ p.name }}</b><i>{{ KINDS.find((k) => k.key === p.kind)?.label ?? p.kind }}</i><StatusTag
            v-if="p.status !== 'ok'"
            v-bind="stateOf(p)"
          /><span v-else>并发 {{ num(p.in_flight) }} / {{ num(p.max_concurrency) }}</span></span>
          <template v-if="usable(p)">
            <span
              class="meter"
              role="img"
              :aria-label="`并发用了 ${p.in_flight} 个，最多 ${p.max_concurrency} 个`"
            ><i :style="{ width: `${Math.min(100, (p.in_flight / (p.max_concurrency || 1)) * 100)}%` }" /></span>
            <small>{{ noteOf(p) }}</small>
          </template>
        </li>
      </ul>
      <dl>
        <div>
          <dt>排队请求</dt><dd>{{ num(data.queue_len) }}</dd>
        </div>
        <div>
          <dt>首字延迟 P95</dt><dd>{{ seconds(data.ttft_p95_ms) }}<small v-if="data.ttft_p95_ms">秒</small></dd>
        </div>
        <div>
          <dt>失败率</dt><dd>{{ data.providers.some((p) => p.requests) ? failRate(data.fail_rate) : '—' }}</dd>
        </div>
      </dl>
    </div>
    <template #foot>
      <FootNote>模型服务有故障时聊天不受影响，只有 AI 功能暂时不能用。</FootNote>
    </template>
  </AdminCard>
</template>

<style scoped>
.body { height: 100%; min-height: 304px; box-sizing: border-box; padding: 16px 20px 20px; display: flex; flex-direction: column; gap: 16px; font-size: 13px; line-height: 20px; font-variant-numeric: tabular-nums; }
.none { flex: 1; margin: 0; display: flex; align-items: center; justify-content: center; color: var(--ink3); }
ul { flex: 1; margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 16px; }
li { display: flex; flex-direction: column; gap: 6px; }
.line { min-height: 22px; display: flex; align-items: center; gap: 8px; color: var(--ink2); }
.line b { min-width: 0; font-weight: 500; color: var(--ink); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.line i { flex: none; margin-right: auto; font-size: 12px; font-style: normal; color: var(--ink3); }
.line > span { flex: none; }
.meter { height: 6px; border-radius: 3px; background: var(--gs); overflow: hidden; }
.meter i { display: block; height: 100%; border-radius: inherit; background: var(--bl); }
small { font-size: 12px; line-height: 18px; color: var(--ink3); }
dl { flex: none; margin: 0; display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); border: 1px solid var(--hl); border-radius: var(--r-ctl); background: var(--th); }
dl > div { min-width: 0; padding: 10px 14px; border-left: 1px solid var(--hl); }
dl > div:first-child { border-left: 0; }
dt { font-size: 12px; line-height: 18px; color: var(--ink2); white-space: nowrap; }
dd { margin: 2px 0 0; font-size: 18px; line-height: 26px; font-weight: 700; }
dd small { margin-left: 4px; font-weight: 400; }
</style>
