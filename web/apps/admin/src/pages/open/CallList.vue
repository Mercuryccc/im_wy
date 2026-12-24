<script setup lang="ts">
/** 调用记录（原型 AdminApps 的“调用记录”页签）：开放接口调用、单点登录和单点退出通知，最近 90 天。 */
import type { OpenApp, OpenCallRecord } from '@im/protocol'
import { ref } from 'vue'
import { listCalls, retryCall } from '../../api/open'
import { AdminCard, AdminTable, CursorPagination, StatusTag, failResult, okResult, type ColumnDef } from '../../components/common'
import MenuIcon from '../../components/MenuIcon.vue'
import AppIcon from './AppIcon.vue'
import CallDetail from './CallDetail.vue'
import RecordFilter from './RecordFilter.vue'
import { useRecords } from './records'
import { callResult } from './results'

const props = defineProps<{ apps: OpenApp[] }>()

const columns: ColumnDef[] = [
  { prop: 'at', label: '时间', width: 128, slot: true },
  { prop: 'app', label: '应用', width: 200, slot: true },
  { prop: 'summary', label: '事件', minWidth: 280 },
  { prop: 'result', label: '结果', width: 152, slot: true, tooltip: false },
  { prop: 'attempts', label: '次数', width: 72, align: 'right' },
  { prop: 'ops', label: '操作', width: 176, align: 'right', fixed: 'right', slot: true, tooltip: false },
]
const { filter, search, summary, empty, timeOf, rows, page, hasNext, loading, failed, next, prev, update } = useRecords<OpenCallRecord>('调用记录', async (q) => {
  const { failed: bad, ...res } = await listCalls(q)
  return { ...res, bad }
})
const detail = ref<InstanceType<typeof CallDetail>>()
const iconOf = (id: number): string | undefined => props.apps.find((a) => a.id === id)?.icon_url

const busy = ref(0)
async function retry({ id }: OpenCallRecord): Promise<void> {
  busy.value = id
  try {
    const now = await retryCall(id)
    update((r) => (r.id === id ? now : r))
    okResult('已加入重发队列，过一会儿刷新看结果')
  } catch (e) {
    failResult(e)
    await search()
  } finally {
    busy.value = 0
  }
}
</script>

<template>
  <AdminCard
    class="calls"
    title="调用记录"
    :sub="summary"
  >
    <template #head>
      <RecordFilter
        v-model="filter"
        :apps="apps"
        :loading="loading"
        @search="search"
      />
    </template>
    <AdminTable
      :columns="columns"
      :rows="rows"
      :loading="loading"
      :empty-text="empty"
    >
      <template #cell-at="{ row }">
        <span class="soft">{{ timeOf(row.at) }}</span>
      </template>
      <template #cell-app="{ row }">
        <span class="app"><AppIcon
          :name="row.app.name"
          :url="iconOf(row.app.id)"
          :size="20"
        /><span>{{ row.app.name }}</span></span>
      </template>
      <template #cell-result="{ row }">
        <StatusTag v-bind="callResult(row.result)" />
      </template>
      <template #cell-ops="{ row }">
        <el-button
          v-if="row.can_retry"
          link
          type="primary"
          :loading="busy === row.id"
          @click="retry(row)"
        >
          <MenuIcon
            name="send"
            :size="14"
          />立即重发
        </el-button>
        <el-button
          link
          type="primary"
          @click="detail?.show(row)"
        >
          详情
        </el-button>
      </template>
    </AdminTable>
    <template #foot>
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
        />只列最近 90 天的，不含消息内容；同时写入操作日志。单点退出通知失败会自动重试，都没有成功的可以立即重发。
      </CursorPagination>
    </template>
    <CallDetail ref="detail" />
  </AdminCard>
</template>

<style scoped>
.soft { color: var(--ink2); }
.app { min-width: 0; display: flex; align-items: center; gap: 8px; }
.app > span:last-child { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
</style>
