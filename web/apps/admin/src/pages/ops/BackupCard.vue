<script setup lang="ts">
/** 备份记录（原型 AdminBackup）。第一页由外面定时取好传进来，进行中的能看到进度；往后翻时才另外取。 */
import type { MonitorBackup, MonitorBackupListResponse } from '@im/protocol'
import { computed, ref, watch } from 'vue'
import { listBackups } from '../../api/monitor'
import { AdminCard, AdminTable, CursorPagination, StatusTag, useCursorPages, type ColumnDef } from '../../components/common'
import { fileSize, fullTime, shortTime } from '../../format'
import { useMedia } from '../../useWide'
import GuideDialog from './GuideDialog.vue'
import LogDialog from './LogDialog.vue'
import { BACKUP_KINDS, backupState } from './backups'

const props = defineProps<{ first: MonitorBackupListResponse }>()

/** 窄时不显示“新增数据”和进度条，状态要看得到。 */
const narrow = useMedia('(max-width: 1439px)')
const columns = computed<ColumnDef[]>(() => [
  { prop: 'started_at', label: '时间', width: 144, slot: true },
  { prop: 'kind', label: '类型', width: 96, slot: true },
  ...(narrow.value ? [] : [{ prop: 'added_bytes', label: '新增数据', width: 112, align: 'right' as const, slot: true }]),
  { prop: 'status', label: '状态', minWidth: narrow.value ? 140 : 200, slot: true, tooltip: false },
  { prop: 'actions', label: '操作', width: 200, align: 'right', fixed: 'right', slot: true, tooltip: false },
])
/**
 * 服务器上只留最近几份成功的，更早的快照已经删了，照着恢复会失败。按顺序数：每一页的游标前面有几份成功的；没有设置保留份数时都算留着。
 * 从备份恢复过以后，快照之后的备份记录会丢，这里会多数到几份已经删掉的，弹窗里有说明。
 */
const before = new Map<string, number>()
async function fetchPage(cursor?: string) {
  const res = cursor ? await listBackups(cursor) : props.first
  let n = cursor ? (before.get(cursor) ?? 0) : 0
  const keep = props.first.policy?.keep || Infinity
  const items = res.items.map((b) => ({ ...b, kept: b.status === 'succeeded' && ++n <= keep }))
  if (res.next_cursor) before.set(res.next_cursor, n)
  return { items, next_cursor: res.next_cursor }
}
const { rows, page, hasNext, loading, first: reload, next, prev } = useCursorPages<MonitorBackup & { kept: boolean }>(fetchPage)
// 翻到后面时不动，回到第一页再换成新的
watch([() => props.first, page], () => {
  if (page.value === 1 && !loading.value) void reload()
}, { immediate: true })

const log = ref<MonitorBackup>()
const restore = ref<MonitorBackup>()
</script>

<template>
  <AdminCard title="备份记录">
    <AdminTable
      :columns="columns"
      :rows="rows"
      :loading="loading"
      empty-text="还没有备份记录"
    >
      <template #cell-started_at="{ row }">
        <span :title="fullTime(row.started_at)">{{ shortTime(row.started_at) }}</span>
      </template>
      <template #cell-kind="{ row }">
        {{ BACKUP_KINDS[row.kind] ?? row.kind }}
      </template>
      <template #cell-added_bytes="{ row }">
        {{ row.status === 'succeeded' ? fileSize(row.added_bytes) : '—' }}
      </template>
      <template #cell-status="{ row }">
        <span class="state">
          <StatusTag v-bind="backupState(row)" />
          <template v-if="row.status === 'running'">
            <span
              v-if="!narrow"
              class="meter"
              role="progressbar"
              aria-label="备份进度"
              :aria-valuenow="row.progress"
            ><i :style="{ width: `${row.progress}%` }" /></span>
            <small>{{ row.progress }}%{{ row.phase ? ` · ${row.phase}` : '' }}</small>
          </template>
          <small
            v-else-if="row.error"
            :title="row.error"
          >{{ row.error }}</small>
        </span>
      </template>
      <template #cell-actions="{ row }">
        <el-button
          v-if="row.kept"
          link
          type="primary"
          @click="restore = row"
        >
          怎么恢复
        </el-button>
        <span
          v-else-if="row.status === 'succeeded'"
          class="gone"
        >已过保留份数</span>
        <el-button
          link
          type="primary"
          @click="log = row"
        >
          查看日志
        </el-button>
      </template>
    </AdminTable>
    <template #foot>
      <CursorPagination
        class="pages"
        :page="page"
        :has-next="hasNext"
        :loading="loading"
        @prev="prev"
        @next="next"
      >
        恢复会用备份覆盖当前数据，开始前自动备份一次当前状态；恢复需要恢复密钥。
      </CursorPagination>
    </template>
    <LogDialog v-model="log" />
    <GuideDialog
      v-model="restore"
      :guide="props.first.restore_guide"
    />
  </AdminCard>
</template>

<style scoped>
.state { min-width: 0; display: flex; align-items: center; gap: 12px; }
.state small { min-width: 0; font-size: 13px; color: var(--ink3); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-variant-numeric: tabular-nums; }
.gone { padding: 0 8px; white-space: nowrap; font-size: 12px; color: var(--ink3); }
.meter { flex: none; width: 120px; height: 6px; border-radius: 3px; background: var(--gs); overflow: hidden; }
.meter i { display: block; height: 100%; border-radius: inherit; background: var(--bl); }
.pages { flex: 1; }
</style>
