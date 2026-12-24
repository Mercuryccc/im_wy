<script setup lang="ts">
/** 失败的后台任务（接口 docs/api/http/monitor.md「死信」）：看原因，重新投递或者放弃。选了队列、没有勾选的，对整个队列操作。 */
import type { MonitorCount, MonitorDeadTask } from '@im/protocol'
import { computed, ref, watch } from 'vue'
import { discardDead, listDead, requeueDead } from '../../api/monitor'
import { AdminTable, CursorPagination, confirmDanger, failResult, okResult, useCursorPages, type ColumnDef } from '../../components/common'
import { shortTime } from '../../format'
import { num } from './kpis'

const props = defineProps<{ labels: Record<string, string> }>()
const emit = defineEmits<{ changed: [] }>()
const shown = defineModel<boolean>({ required: true })

const columns: ColumnDef[] = [
  { prop: 'dead_at', label: '失败时间', width: 128, slot: true },
  { prop: 'queue', label: '队列', width: 136, slot: true },
  { prop: 'summary', label: '任务', minWidth: 176 },
  { prop: 'attempts', label: '试过', width: 80, align: 'right', slot: true },
  { prop: 'last_error', label: '最后一次的原因', minWidth: 280 },
]
const queue = ref('')
const picked = ref<MonitorDeadTask[]>([])
const counts = ref<MonitorCount[]>([])
const busy = ref(false)
const name = (q: string): string => props.labels[q] ?? q

const { rows, page, hasNext, loading, failed, first, next, prev } = useCursorPages<MonitorDeadTask>(async (cursor) => {
  const res = await listDead({ queue: queue.value || undefined, cursor })
  counts.value = res.pending_by_queue
  return res
})
watch(shown, (on) => {
  if (!on) return
  queue.value = ''
  void first()
})

/** 要操作的：勾选的；没有勾选时是选中的整个队列。 */
const target = computed(() => {
  if (picked.value.length) return { n: picked.value.length, what: `选中的 ${num(picked.value.length)} 个`, body: { ids: picked.value.map((t) => t.id) } }
  const all = counts.value.find((c) => c.key === queue.value)
  return all?.count ? { n: all.count, what: `“${name(all.key)}”的全部 ${num(all.count)} 个`, body: { queue: all.key } } : undefined
})

async function act(kind: 'requeue' | 'discard'): Promise<void> {
  const t = target.value
  if (!t) return
  if (kind === 'discard' && !(await confirmDanger(`放弃${t.what}任务？`, { title: '放弃失败的任务', detail: '放弃以后不再处理，也不能再投递。例如放弃了建搜索索引的任务，那些消息要等每天 04:00 的对账补上才能搜到。', confirmText: '放弃' }))) return
  busy.value = true
  try {
    const res = await (kind === 'requeue' ? requeueDead : discardDead)(t.body)
    okResult(`${kind === 'requeue' ? '已重新投递' : '已放弃'} ${num(res.done)} 个${res.skipped ? `，${num(res.skipped)} 个别人已经处理过` : ''}`)
    emit('changed')
  } catch (e) {
    failResult(e)
  } finally {
    busy.value = false
  }
  await first()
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
        placeholder="全部队列"
        clearable
        value-on-clear=""
        @change="first"
      >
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
        :columns="columns"
        :rows="rows"
        :loading="loading"
        :empty-text="failed ? '没有取到' : '没有失败的任务'"
        selectable
        @select="(list) => (picked = list)"
      >
        <template #cell-dead_at="{ row }">
          {{ shortTime(row.dead_at) }}
        </template>
        <template #cell-queue="{ row }">
          {{ name(row.queue) }}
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
.pages { margin-top: 12px; }
</style>
