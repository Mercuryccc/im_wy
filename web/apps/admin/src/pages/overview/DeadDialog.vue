<script setup lang="ts">
/**
 * 失败的后台任务（接口 docs/api/http/monitor.md「死信」）：看原因，重新投递或者放弃。选了队列、没有勾选的，对整个队列操作。
 * 处理勾选的以后留在这一页，结果写在原来的行上；处理整个队列以后从第一页重新取。
 */
import type { MonitorCount, MonitorDeadTask } from '@im/protocol'
import { computed, ref, watch } from 'vue'
import { discardDead, listDead, requeueDead } from '../../api/monitor'
import { AdminTable, CursorPagination, StatusTag, confirmDanger, failResult, okResult, useCursorPages, warnResult, type ColumnDef } from '../../components/common'
import { shortTime } from '../../format'
import { num } from './kpis'

const props = defineProps<{ labels: Record<string, string> }>()
const emit = defineEmits<{ changed: [] }>()
const shown = defineModel<boolean>({ required: true })

const columns: ColumnDef[] = [
  { prop: 'dead_at', label: '失败时间', width: 128, slot: true },
  { prop: 'queue', label: '队列', width: 136, slot: true },
  { prop: 'summary', label: '任务', minWidth: 176, slot: true },
  { prop: 'attempts', label: '试过', width: 80, align: 'right', slot: true },
  { prop: 'last_error', label: '最后一次的原因', minWidth: 280 },
]
const queue = ref('')
const picked = ref<MonitorDeadTask[]>([])
const counts = ref<MonitorCount[]>([])
const busy = ref(false)
const table = ref<{ clearSelection: () => void }>()
/** 刚处理过的任务和结果。 */
const marks = ref(new Map<number, string>())
const name = (q: string): string => props.labels[q] ?? q

const { rows, page, hasNext, loading, failed, first, next, prev } = useCursorPages<MonitorDeadTask>(async (cursor) => {
  const res = await listDead({ queue: queue.value || undefined, cursor })
  counts.value = res.pending_by_queue
  if (!cursor) marks.value.clear()
  return res
})
watch(shown, (on) => {
  if (!on) return
  queue.value = ''
  void first()
})

/** 要操作的：勾选的；没有勾选时是选中的整个队列。 */
const target = computed(() => {
  if (picked.value.length) return { picked: picked.value, what: `选中的 ${num(picked.value.length)} 个`, body: { ids: picked.value.map((t) => t.id) } }
  const all = counts.value.find((c) => c.key === queue.value)
  return all?.count ? { what: `“${name(all.key)}”的全部 ${num(all.count)} 个`, body: { queue: all.key } } : undefined
})

async function act(kind: 'requeue' | 'discard'): Promise<void> {
  const t = target.value
  if (!t) return
  if (kind === 'discard' && !(await confirmDanger(`放弃${t.what}任务？`, { title: '放弃失败的任务', detail: '放弃以后不再处理，也不能再投递。例如放弃了建搜索索引的任务，那些消息要等每天 04:00 的对账补上才能搜到。', confirmText: '放弃' }))) return
  busy.value = true
  try {
    const res = await (kind === 'requeue' ? requeueDead : discardDead)(t.body)
    const did = kind === 'requeue' ? '已重新投递' : '已放弃'
    const why = kind === 'requeue' ? '没有投递：已经被处理过，或者原队列已经不用了（只能放弃）' : '已经处理过'
    const say = [res.done && `${did} ${num(res.done)} 个`, res.skipped && `${num(res.skipped)} 个${why}`].filter(Boolean).join('，')
    ;(res.done ? okResult : warnResult)(say || '没有要处理的任务')
    emit('changed')
    if (t.picked) mark(t.picked, res.skipped ? '已处理，结果以刷新后为准' : did, !res.skipped)
    else await first()
  } catch (e) {
    failResult(e)
  } finally {
    busy.value = false
  }
}

/** 接口只说跳过了几个，不说是哪几个：有跳过的时候不下结论，各队列的个数也不减。 */
function mark(tasks: MonitorDeadTask[], text: string, all: boolean): void {
  for (const task of tasks) {
    marks.value.set(task.id, text)
    const c = counts.value.find((x) => x.key === task.queue)
    if (c && all) c.count--
  }
  table.value?.clearSelection()
}
</script>

<template>
  <el-dialog
    v-model="shown"
    title="失败的后台任务"
    width="1040px"
    align-center
  >
    <div class="bar">
      <el-select
        v-model="queue"
        aria-label="队列"
        :empty-values="[null, undefined]"
        @change="first"
      >
        <el-option
          label="全部队列"
          value=""
        />
        <el-option
          v-for="c in counts"
          :key="c.key"
          :label="`${name(c.key)}（${num(c.count)}）`"
          :value="c.key"
        />
      </el-select>
      <span class="tip">{{ target ? `对${target.what}操作` : '勾选任务，或者选一个队列一起处理' }}</span>
      <el-button
        :disabled="!target || busy"
        @click="act('discard')"
      >
        放弃
      </el-button>
      <el-button
        type="primary"
        :disabled="!target || busy"
        @click="act('requeue')"
      >
        重新投递
      </el-button>
    </div>
    <div class="list">
      <AdminTable
        ref="table"
        :columns="columns"
        :rows="rows"
        :loading="loading"
        :empty-text="failed ? '没有取到' : '没有失败的任务'"
        selectable
        :can-select="(row: MonitorDeadTask) => !marks.has(row.id)"
        @select="(list) => (picked = list)"
      >
        <template #cell-dead_at="{ row }">
          {{ shortTime(row.dead_at) }}
        </template>
        <template #cell-queue="{ row }">
          {{ name(row.queue) }}
        </template>
        <template #cell-summary="{ row }">
          <StatusTag
            v-if="marks.has(row.id)"
            class="mark"
            kind="neutral"
            :text="marks.get(row.id)!"
          />{{ row.summary }}
        </template>
        <template #cell-attempts="{ row }">
          {{ row.attempts }} 次
        </template>
      </AdminTable>
    </div>
    <CursorPagination
      class="pages"
      :page="page"
      :has-next="hasNext"
      :loading="loading"
      :failed="failed"
      @prev="prev"
      @next="next"
    />
  </el-dialog>
</template>

<style scoped>
.bar { margin-bottom: 12px; display: flex; align-items: center; gap: 8px; }
.bar .el-select { width: 240px; }
.tip { flex: 1; font-size: 13px; line-height: 20px; color: var(--ink3); }
.list { max-height: 60vh; overflow: auto; border: 1px solid var(--hl); border-radius: var(--r-ctl); }
.mark { margin-right: 8px; }
.pages { margin-top: 12px; }
</style>
