<script setup lang="ts">
/** 知识库索引（原型 AdminAIUsage）：文件库的文件进了多少、哪些没有进去、为什么。个人空间、群空间的文件不给文件名，不显示。 */
import { fileBadge } from '@im/core'
import type { AIKBJob, AIKBJobQuery } from '@im/protocol'
import { computed, ref, watch } from 'vue'
import { getKBStats, listKBJobs, rebuildKB, retryKB } from '../../api/ai'
import MenuIcon from '../../components/MenuIcon.vue'
import WaitNote from '../../components/WaitNote.vue'
import { AdminCard, AdminTable, CursorPagination, NoteBar, StatusTag, confirmDanger, failResult, okResult, useCursorPages, type ColumnDef } from '../../components/common'
import { fullTime, shortTime } from '../../format'
import { usePolling } from '../../usePolling'
import MoreLink from '../open/MoreLink.vue'
import { num } from '../overview/kpis'
import { KB_STATES, resultOf } from './knowledge'

const COLUMNS: ColumnDef[] = [
  { prop: 'updated_at', label: '时间', width: 132, slot: true },
  { prop: 'file_name', label: '文件', minWidth: 200, slot: true },
  { prop: 'space', label: '空间', minWidth: 120, slot: true },
  { prop: 'status', label: '结果', minWidth: 200, slot: true },
]
const LIMIT = 10

const status = ref('all')
const query = (): AIKBJobQuery => ({ status: status.value === 'all' ? undefined : status.value, limit: LIMIT })
const { data, failed, load } = usePolling(async (signal) => {
  const wanted = status.value
  const [stats, jobs] = await Promise.all([getKBStats(signal), listKBJobs(query(), signal)])
  return { stats, jobs, status: wanted }
}, 30_000)
/** 换了条件，新的还没有取到。 */
const waiting = computed(() => data.value?.status !== status.value)
const stats = computed(() => data.value?.stats)
/** 服务端没有接搜索服务：没有知识库，数和列表都是以前留下的。 */
const off = computed(() => stats.value?.available === false)
/** 最近一次全量重建没有完成。 */
const broken = computed(() => stats.value?.rebuild_status === 'failed')
watch(status, () => void load())

const { rows, page, hasNext, loading, first, next, prev } = useCursorPages<AIKBJob>(async (cursor) => (cursor ? listKBJobs({ ...query(), cursor }) : data.value!.jobs))
// 翻到后面时不动，回到第一页再换成新的；换了条件的从头看
watch([data, page], ([now], [old]) => {
  if (now && (now.status !== old?.status || (page.value === 1 && !loading.value))) void first()
})

const sub = computed(() => {
  if (!stats.value) return ''
  const { rebuilding, rebuild_started_at: at } = stats.value
  return [!off.value && !broken.value && (rebuilding ? `正在全量重建，${shortTime(at)} 开始` : at && `上次全量重建 ${shortTime(at)}`), failed.value && '最新的没有取到'].filter(Boolean).join(' · ')
})

const busy = ref(false)
async function run(work: () => Promise<number>, done: (n: number) => string): Promise<void> {
  if (busy.value) return
  busy.value = true
  try {
    okResult(done(await work()))
  } catch (e) {
    failResult(e)
  } finally {
    await load()
    await first() // 翻到后面的也从头看新的
    busy.value = false
  }
}
const retry = (): Promise<void> => run(retryKB, (n) => (n ? `${num(n)} 个文件重新排队了` : '现在没有失败的文件'))
async function rebuild(): Promise<void> {
  const ok = await confirmDanger('全量重建知识库索引？', {
    title: '全量重建',
    detail: ['全部文件重新写一遍索引，文件多时要比较久；重建期间知识库问答照常使用原来的索引。', '平时不需要，检索明显不对、或者更新说明要求时才用。'],
    confirmText: '开始重建',
  })
  if (ok) await run(rebuildKB, (n) => `开始全量重建，一共 ${num(n)} 个文件`)
}
</script>

<template>
  <AdminCard
    title="知识库索引"
    :sub="sub"
  >
    <template
      v-if="!off"
      #head
    >
      <el-select
        v-model="status"
        class="status"
        aria-label="结果"
      >
        <el-option
          v-for="s in KB_STATES"
          :key="s.value"
          v-bind="s"
        />
      </el-select>
      <el-button
        v-if="stats?.failed"
        :loading="busy"
        @click="retry"
      >
        <MenuIcon
          name="refresh"
          :size="16"
        />重试失败的文件
      </el-button>
      <el-button
        v-if="stats && !stats.rebuilding"
        :disabled="busy"
        @click="rebuild"
      >
        全量重建…
      </el-button>
    </template>
    <NoteBar
      v-if="broken && !off"
      kind="warn"
      class="broken"
    >
      {{ shortTime(stats!.rebuild_started_at) }} 的全量重建没有完成，可以再点一次。原因见概览页的最近事件。
      <template #extra>
        <MoreLink to="/overview">
          去看
        </MoreLink>
      </template>
    </NoteBar>
    <dl v-if="stats && !off">
      <div><dt>已入库</dt><dd><b>{{ num(stats.done) }}</b> 个文件</dd></div>
      <div :title="stats.oldest_pending_at ? `最早的一个从 ${fullTime(stats.oldest_pending_at)} 开始等` : ''">
        <dt>解析中</dt><dd><b>{{ num(stats.pending) }}</b> 个</dd>
      </div>
      <div><dt>失败</dt><dd><b>{{ num(stats.failed) }}</b> 个</dd></div>
      <div><dt>跳过</dt><dd><b>{{ num(stats.skipped) }}</b> 个</dd></div>
    </dl>
    <p
      v-if="off"
      class="off"
    >
      没有接上搜索服务，知识库不可用
    </p>
    <WaitNote
      v-else-if="waiting"
      what="知识库索引"
      :failed="failed"
      @retry="load"
    />
    <AdminTable
      v-else
      :columns="COLUMNS"
      :rows="rows"
      row-key="file_id"
      :loading="loading"
      :empty-text="status === 'all' ? '还没有文件进入知识库索引；文件库里已经有文件的，点“全量重建…”放进来' : '没有这样的文件'"
    >
      <template #cell-updated_at="{ row }">
        <span :title="fullTime(row.updated_at)">{{ shortTime(row.updated_at) }}</span>
      </template>
      <template #cell-file_name="{ row }">
        <template v-if="row.file_name">
          <span
            class="type"
            :class="fileBadge(row.file_name).cls"
            aria-hidden="true"
          >{{ fileBadge(row.file_name).label }}</span>{{ row.file_name }}
        </template><span
          v-else
          class="quiet"
          title="个人空间、群空间里的文件，后台看不到名称"
        >不显示文件名</span>
      </template>
      <template #cell-space="{ row }">
        {{ row.space.name || '—' }}
      </template>
      <template #cell-status="{ row }">
        <StatusTag v-bind="resultOf(row).state" /><span class="quiet why">{{ resultOf(row).why }}</span>
      </template>
    </AdminTable>
    <template
      v-if="!waiting && !off"
      #foot
    >
      <CursorPagination
        :page="page"
        :has-next="hasNext"
        :loading="loading"
        @prev="prev"
        @next="next"
      >
        压缩包、图片、音视频和有密码的文件不入库；扫描件要能抽取到文字。
      </CursorPagination>
    </template>
  </AdminCard>
</template>

<style scoped>
.status { width: 120px; }
.broken { margin: 16px 20px; }
.off { min-height: 304px; margin: 0; display: flex; align-items: center; justify-content: center; font-size: 13px; line-height: 20px; color: var(--ink2); }
dl { margin: 0; display: grid; grid-template-columns: 1.6fr repeat(3, minmax(0, 1fr)); border-bottom: 1px solid var(--hl); font-size: 13px; line-height: 20px; color: var(--ink2); font-variant-numeric: tabular-nums; }
dl > div { min-width: 0; padding: 12px 20px; border-left: 1px solid var(--hl); display: flex; align-items: baseline; gap: 8px; white-space: nowrap; }
dl > div:first-child { border-left: 0; }
dd { margin: 0; font-size: 12px; }
dd b { margin-right: 4px; font-size: 14px; font-weight: 700; color: var(--ink); }
div:first-child > dd b { font-size: 20px; }
.type { display: inline-block; width: 28px; height: 28px; margin-right: 8px; border-radius: 6px; background: var(--neu-bg); color: var(--neu-tx); font-size: 9px; line-height: 28px; font-weight: 700; text-align: center; vertical-align: middle; }
.type.doc { background: var(--doc); color: var(--doc-tx); }
.type.xls { background: var(--xls); color: var(--xls-tx); }
.type.pdf { background: var(--pdf); color: var(--pdf-tx); }
.quiet { color: var(--ink3); }
.why { margin-left: 8px; font-size: 13px; }
</style>
