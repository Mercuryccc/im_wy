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
  { prop: 'actions', label: '操作', width: 176, align: 'right', fixed: 'right', slot: true, tooltip: false },
])
const { rows, page, hasNext, loading, first, next, prev } = useCursorPages<MonitorBackup>(async (cursor) => (cursor ? listBackups(cursor) : props.first))
// 翻到后面时不动，回到第一页再换成新的
watch([() => props.first, page], () => {
  if (page.value === 1 && !loading.value) void first()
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
          v-if="row.status === 'succeeded'"
          link
          type="primary"
          @click="restore = row"
        >
          怎么恢复
        </el-button>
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
.meter { flex: none; width: 120px; height: 6px; border-radius: 3px; background: var(--gs); overflow: hidden; }
.meter i { display: block; height: 100%; border-radius: inherit; background: var(--bl); }
.pages { flex: 1; }
</style>
