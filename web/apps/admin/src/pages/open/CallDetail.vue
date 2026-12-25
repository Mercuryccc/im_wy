<script setup lang="ts">
/** 一条调用记录的详情（原型 AdminApps“调用记录”的“详情”）：只有结果、来源和耗时，没有消息内容。 */
import type { OpenCallRecord } from '@im/protocol'
import { computed, ref } from 'vue'
import { StatusTag } from '../../components/common'
import { exactTime } from '../../format'
import { callResult, reasonText } from './results'

const record = ref<OpenCallRecord>()
const visible = ref(false)
function show(r: OpenCallRecord): void {
  record.value = r
  visible.value = true
}
defineExpose({ show })

const lines = computed(() => {
  const r = record.value
  if (!r) return []
  return [
    { label: '时间', text: exactTime(r.at) },
    { label: '应用', text: r.app.name },
    { label: '事件', text: r.summary },
    ...(r.error_code ? [{ label: '原因', text: reasonText(r.error_code), code: r.error_code }] : []),
    { label: 'HTTP 状态', text: String(r.http_status ?? '—') },
    { label: '来源 IP', text: r.ip || '—' },
    { label: '耗时', text: r.event === 'sso_login' ? '—' : `${r.latency_ms} 毫秒` },
    { label: '次数', text: String(r.attempts) },
    { label: '请求编号', text: r.request_id || '—' },
    { label: '记录编号', text: String(r.id) },
  ]
})
</script>

<template>
  <el-drawer
    v-model="visible"
    title="调用详情"
  >
    <dl v-if="record">
      <dt>结果</dt>
      <dd><StatusTag v-bind="callResult(record.result)" /></dd>
      <template
        v-for="l in lines"
        :key="l.label"
      >
        <dt>{{ l.label }}</dt>
        <dd>{{ l.text }}<small v-if="l.code">{{ l.code }}</small></dd>
      </template>
    </dl>
  </el-drawer>
</template>

<style scoped>
dl { margin: 0; display: grid; grid-template-columns: 104px minmax(0, 1fr); gap: 12px 16px; font-size: 14px; line-height: 22px; }
dt { color: var(--ink3); }
dd { margin: 0; color: var(--ink); overflow-wrap: anywhere; font-variant-numeric: tabular-nums; }
small { margin-left: 8px; font-size: 12px; color: var(--ink3); }
</style>
