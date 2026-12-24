<script setup lang="ts">
/** 后台任务：各队列积压了多少、等了多久、有几个失败。 */
import type { MonitorOverview } from '@im/protocol'
import { computed } from 'vue'
import { AdminCard, AdminTable, NoteBar, StatusTag, type ColumnDef } from '../../components/common'
import { num } from './kpis'
import { duration, queueRows } from './tasks'

const props = defineProps<{ overview: MonitorOverview }>()
const emit = defineEmits<{ dead: [] }>()

const right = { width: 120, align: 'right' as const, slot: true }
const columns: ColumnDef[] = [
  { prop: 'label', label: '队列', minWidth: 160 },
  { prop: 'ready', label: '等待', ...right },
  { prop: 'unacked', label: '正在做', ...right },
  { prop: 'retrying', label: '等待重试', ...right },
  { prop: 'oldest', label: '等得最久的', ...right, width: 144 },
  { prop: 'dead', label: '失败', ...right },
]
const rows = computed(() => queueRows(props.overview))
const dead = computed(() => rows.value.reduce((n, r) => n + r.dead, 0))
const waiting = computed(() => rows.value.reduce((n, r) => n + r.ready + (r.unacked ?? 0) + (r.retrying ?? 0), 0))
const idle = computed(() => props.overview.queues.every((q) => q.consumers === 0))
</script>

<template>
  <AdminCard
    title="后台任务"
    :sub="waiting ? `${num(waiting)} 个没有做完` : '都做完了'"
  >
    <template
      v-if="dead"
      #head
    >
      <el-button @click="emit('dead')">
        失败的任务
      </el-button>
    </template>
    <NoteBar
      v-if="idle"
      kind="warn"
      class="note"
    >
      没有程序在处理后台任务：im-worker 没有运行，或者连不上 RabbitMQ。收发消息不受影响，搜索和预览会晚一些。
    </NoteBar>
    <AdminTable
      :columns="columns"
      :rows="rows"
    >
      <template #cell-ready="{ row }">
        {{ num(row.ready) }}
      </template>
      <template #cell-unacked="{ row }">
        {{ row.unacked === undefined ? '—' : num(row.unacked) }}
      </template>
      <template #cell-retrying="{ row }">
        {{ row.retrying === undefined ? '—' : num(row.retrying) }}
      </template>
      <template #cell-oldest="{ row }">
        {{ row.oldest ? duration(row.oldest) : '—' }}
      </template>
      <template #cell-dead="{ row }">
        <StatusTag
          v-if="row.dead"
          kind="warn"
          :text="num(row.dead)"
        /><template v-else>
          —
        </template>
      </template>
    </AdminTable>
  </AdminCard>
</template>

<style scoped>
.note { margin: 12px 20px; }
</style>
