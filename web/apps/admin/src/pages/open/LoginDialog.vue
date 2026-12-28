<script setup lang="ts">
/** 单点登录、单点退出和退出通知的全部记录（docs/api/http/apps.md「最近登录」）：按系统、结果、日期查，最近 90 天。 */
import type { SSOConnectedApp, SSOLoginRecord } from '@im/protocol'
import { computed } from 'vue'
import { listLogins } from '../../api/open'
import { AdminTable, CursorPagination, StatusTag, type ColumnDef } from '../../components/common'
import MenuIcon from '../../components/MenuIcon.vue'
import PersonCell from '../org/PersonCell.vue'
import RecordFilter from './RecordFilter.vue'
import { useRecords } from './records'
import { METHODS, loginName, loginResult, loginText } from './results'

const props = defineProps<{ apps: SSOConnectedApp[] }>()
const shown = defineModel<boolean>({ required: true })

const columns: ColumnDef[] = [
  { prop: 'at', label: '时间', width: 128, slot: true },
  { prop: 'user', label: '人员', width: 176, slot: true },
  { prop: 'app', label: '系统', minWidth: 240, slot: true },
  { prop: 'method', label: '登录方式', width: 136, slot: true },
  { prop: 'ip', label: '来源 IP', width: 144, slot: true },
  { prop: 'result', label: '结果', width: 208, slot: true, tooltip: false },
]
const { filter, search, summary, empty, timeOf, rows, page, hasNext, loading, failed, next, prev } = useRecords<SSOLoginRecord>('登录记录', async (q) => {
  const { rejected: bad, ...res } = await listLogins(q)
  return { ...res, bad }
})
const options = computed(() => props.apps.map((a) => a.app))
</script>

<template>
  <el-dialog
    v-model="shown"
    class="logins"
    title="登录记录"
    width="1120px"
    align-center
  >
    <div class="bar">
      <span>{{ summary }}（含退出和退出通知）</span>
      <RecordFilter
        v-model="filter"
        :apps="options"
        :loading="loading"
        @search="search"
      />
    </div>
    <div class="table">
      <AdminTable
        :columns="columns"
        :rows="rows"
        :loading="loading"
        :empty-text="empty"
      >
        <template #cell-at="{ row }">
          <span class="soft">{{ timeOf(row.at) }}</span>
        </template>
        <template #cell-user="{ row }">
          <PersonCell
            class="near"
            :name="loginName(row)"
            :icon="row.user ? undefined : 'users'"
            :size="24"
          />
        </template>
        <template #cell-app="{ row }">
          {{ loginText(row) }}
        </template>
        <template #cell-method="{ row }">
          <span class="soft">{{ METHODS[row.method ?? ''] ?? row.method ?? '—' }}</span>
        </template>
        <template #cell-ip="{ row }">
          <span class="soft">{{ row.ip || '—' }}</span>
        </template>
        <template #cell-result="{ row }">
          <StatusTag v-bind="loginResult(row.result)" />
        </template>
      </AdminTable>
    </div>
    <CursorPagination
      :page="page"
      :has-next="hasNext"
      :loading="loading"
      :failed="failed"
      @prev="prev"
      @next="next"
    >
      <MenuIcon
        name="info"
        :size="14"
      />只列最近 90 天的。每查一次会记一条操作日志。
    </CursorPagination>
  </el-dialog>
</template>

<style scoped>
.bar { margin-bottom: 16px; display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 8px 16px; font-size: 13px; line-height: 20px; color: var(--ink3); }
.table { max-height: calc(100vh - 320px); margin-bottom: 16px; overflow: auto; border: 1px solid var(--card-ln); border-radius: var(--r-ctl); }
.soft { color: var(--ink2); }
.near { gap: 8px; }
.near :deep(b) { font-weight: 400; }
</style>
