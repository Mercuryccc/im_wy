<script setup lang="ts">
/** 哈希链校验（计划「操作日志页面」；接口 docs/api/http/audit.md「哈希链校验」）：每天自动校验一次，也可以马上校验一次。读状态不写操作日志。 */
import type { AuditChainStatus, AuditChainVerify } from '@im/protocol'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { getChain, startVerify } from '../../api/audit'
import { AdminCard, AdminTable, NoteBar, StatusTag, failResult, okResult, type ColumnDef } from '../../components/common'
import { dayTime, shortTime } from '../../format'

type Kind = 'ok' | 'bad' | 'warn' | 'info' | 'neutral'
const RESULTS: Record<string, { kind: Kind; text: string }> = {
  ok: { kind: 'ok', text: '完整' },
  broken: { kind: 'bad', text: '有断裂' },
  failed: { kind: 'warn', text: '没有完成' },
  running: { kind: 'info', text: '校验中' },
  unknown: { kind: 'neutral', text: '还没有校验过' },
}
const TRIGGERS: Record<string, string> = { schedule: '每日任务', manual: '手动', imctl: '服务器命令' }
const columns: ColumnDef[] = [
  { prop: 'started_at', label: '开始时间', width: 144, slot: true },
  { prop: 'trigger', label: '触发方式', width: 168, slot: true },
  { prop: 'status', label: '结果', width: 120, slot: true },
  { prop: 'range', label: '日志编号', width: 176, slot: true },
  { prop: 'used', label: '用时', width: 104, slot: true },
  { prop: 'msg', label: '说明', minWidth: 240 },
]

const props = withDefaults(defineProps<{ pollMs?: number }>(), { pollMs: 2000 })
const chain = ref<AuditChainStatus>()
const failed = ref(false)
const busy = ref(false)
const history = ref(false)
/** 自己发起的这次，结束后提示结果。 */
let mine = 0
let timer: ReturnType<typeof setTimeout> | undefined
let gone = false

/** 有校验在进行时每隔 pollMs 取一次，直到结束；没有取到就停下来，点“刷新”再取。 */
async function load(): Promise<void> {
  clearTimeout(timer)
  busy.value = true
  try {
    chain.value = await getChain()
    failed.value = false
    const done = chain.value.history.find((v) => v.id === mine)
    if (done) {
      mine = 0
      if (done.status === 'ok') okResult(done.msg)
      else failResult(done.msg)
    }
    if (chain.value.running && !gone) timer = setTimeout(load, props.pollMs)
  } catch (e) {
    failed.value = true
    failResult(e)
  } finally {
    busy.value = false
  }
}
onMounted(load)
onBeforeUnmount(() => {
  gone = true
  clearTimeout(timer)
})

async function verify(): Promise<void> {
  busy.value = true
  try {
    mine = (await startVerify()).id
  } catch (e) {
    failResult(e) // 别人刚发起了一次的，下面取到以后显示它的进度
  }
  await load()
}

const running = computed(() => (failed.value ? null : (chain.value?.running ?? null)))
const last = computed(() => chain.value?.history[0])
/** 结论来自最近一次做完的；没有完成的不算。 */
const base = computed(() => chain.value?.history.find((v) => v.status !== 'failed'))
const state = computed(() => (running.value ? RESULTS.running! : (RESULTS[chain.value?.state ?? ''] ?? RESULTS.unknown!)))
function percent(v: AuditChainVerify): string {
  const all = v.to_id - v.from_id + 1
  return all > 0 && v.to_id ? `${Math.min(99, Math.floor((v.checked / all) * 100))}%` : '正在开始'
}
const who = (v: AuditChainVerify): string => [TRIGGERS[v.trigger] ?? v.trigger, v.operator?.display_name].filter(Boolean).join(' · ')
function used(v: AuditChainVerify): string {
  if (!v.finished_at) return '—'
  const s = Math.round((new Date(v.finished_at).getTime() - new Date(v.started_at).getTime()) / 1000)
  return s < 1 ? '不到 1 秒' : s < 60 ? `${s} 秒` : `${Math.floor(s / 60)} 分 ${s % 60} 秒`
}
const facts = computed(() => {
  const c = chain.value
  const anchor = c?.latest_anchor
  const lost = c?.anchor_unreadable
  const pruned = c?.pruned_before_id ? `编号 ${c.pruned_before_id} 以前的已清理` : c ? '没有清理过' : '—'
  return [
    { label: running.value ? '正在校验' : '最近一次校验', text: running.value ? `${percent(running.value)} · ${who(running.value)}` : base.value ? `${shortTime(base.value.started_at)} · ${who(base.value)}` : '—' },
    { label: '已校验', text: (running.value ?? base.value) ? `${(running.value ?? base.value)!.checked} 条` : '—' },
    { label: '最近一次锚定', text: anchor ? `${shortTime(anchor.at)} · 编号 ${anchor.log_id}` : lost ? '读不到' : '—', hash: anchor?.hash },
    { label: '最新一条日志', text: c?.latest_id ? `编号 ${c.latest_id}` : '—', hash: c?.latest_id ? c.latest_hash : undefined },
    { label: '按保留期清理', text: !lost ? pruned : anchor ? '没有清理记录，但前面的日志不在了，无法确定' : '锚点读不到，无法确定' },
  ]
})
</script>

<template>
  <AdminCard
    title="哈希链校验"
    padded
  >
    <template #head>
      <StatusTag
        v-if="chain && !failed"
        v-bind="state"
      />
      <el-button
        v-if="chain?.history.length"
        @click="history = true"
      >
        校验记录
      </el-button>
      <el-button
        v-if="failed"
        :disabled="busy"
        @click="load"
      >
        刷新
      </el-button>
      <el-button
        v-else
        :disabled="busy || !!running || !chain"
        @click="verify"
      >
        立即校验
      </el-button>
    </template>
    <p
      v-if="failed"
      class="intro"
    >
      校验结果没有取到，请点“刷新”重试。
    </p>
    <template v-else>
      <NoteBar
        v-if="chain?.state === 'broken' && base"
        kind="bad"
        class="note"
      >
        {{ shortTime(base.started_at) }} 校验发现断裂：{{ base.msg }}。后面的日志没有再往下校验，请尽快联系运维核对。
      </NoteBar>
      <NoteBar
        v-if="chain?.anchor_unreadable"
        kind="warn"
        class="note"
      >
        <template v-if="chain.latest_anchor">
          第一条日志已经不在，又没有清理记录：可能是每天另存的哈希（锚点文件）丢失过，也可能是日志被人删除。请联系运维核对。
        </template>
        <template v-else>
          每天另存的哈希（锚点文件）读不到、不见了或者被改动过，查不出整段重写，也不知道日志清理到了哪里。请联系运维核对。
        </template>
      </NoteBar>
      <NoteBar
        v-if="last?.status === 'failed'"
        kind="warn"
        class="note"
      >
        {{ shortTime(last.started_at) }} 的一次{{ last.msg }}。{{ base ? '下面是再往前一次的结果。' : '' }}
      </NoteBar>
      <dl>
        <div
          v-for="f in facts"
          :key="f.label"
        >
          <dt>{{ f.label }}</dt>
          <dd>
            {{ f.text }}<small
              v-if="f.hash"
              :title="f.hash"
            >{{ f.hash.slice(0, 12) }}…</small>
          </dd>
        </div>
      </dl>
    </template>
    <el-dialog
      v-model="history"
      title="校验记录"
      width="1040px"
      align-center
    >
      <p class="intro">
        每条日志都带着上一条的哈希，内容被改、中间被删，校验时都能查出来。每天自动校验一次，并把当时最新一条的哈希另存一份（锚定），整段重写也能查出来。下面是最近 30 次，从新到旧；都没有完成时，最后另列最近一次有结论的。
      </p>
      <div class="records">
        <AdminTable
          :columns="columns"
          :rows="chain?.history ?? []"
        >
          <template #cell-started_at="{ row }">
            <span class="soft">{{ dayTime(row.started_at) }}</span>
          </template>
          <template #cell-trigger="{ row }">
            {{ who(row) }}
          </template>
          <template #cell-status="{ row }">
            <StatusTag v-bind="RESULTS[row.status] ?? { text: row.status }" />
          </template>
          <template #cell-range="{ row }">
            <span class="soft">{{ row.to_id ? `${row.from_id} 到 ${row.to_id}` : '—' }}</span>
          </template>
          <template #cell-used="{ row }">
            <span class="soft">{{ used(row) }}</span>
          </template>
        </AdminTable>
      </div>
    </el-dialog>
  </AdminCard>
</template>

<style scoped>
.note { margin-bottom: 12px; }
.intro { margin: 0; font-size: 13px; line-height: 20px; color: var(--ink3); }
dl { margin: 0; display: grid; grid-template-columns: repeat(auto-fit, minmax(232px, 1fr)); gap: 16px 24px; }
dt { font-size: 12px; line-height: 18px; color: var(--ink3); }
dd { margin: 4px 0 0; font-size: 14px; line-height: 22px; color: var(--ink); font-variant-numeric: tabular-nums; }
dd small { margin-left: 8px; font-size: 12px; color: var(--ink3); }
.records { margin-top: 12px; max-height: 60vh; overflow: auto; border: 1px solid var(--hl); border-radius: var(--r-ctl); }
.soft { color: var(--ink2); }
</style>
