<script setup lang="ts">
/** 操作日志（原型 AdminAudit 的“操作日志”标签页；接口 docs/api/http/audit.md）。只读，只有系统管理员能用。 */
import type { AuditLogEntry, AuditLogQuery } from '@im/protocol'
import { computed, onMounted, ref } from 'vue'
import { listLogs } from '../../api/audit'
import { reasonOf } from '../../api/http'
import MenuIcon from '../../components/MenuIcon.vue'
import { AdminCard, AdminPage, AdminTable, CursorPagination, NoteBar, failResult, useCursorPages, type ColumnDef } from '../../components/common'
import { dayTime } from '../../format'
import { useWide } from '../../useWide'
import PersonCell from '../org/PersonCell.vue'
import ChainCard from './ChainCard.vue'
import LogDetail from './LogDetail.vue'
import LogFilter from './LogFilter.vue'
import { NOT_PEOPLE, ROLES, blank, byActor, byTarget, filtered, onlyRecent, toQuery, type LogFilter as Filter } from './logs'

/** 从别的页面过来时先选好的操作，例如统一认证页的“sso.”（整个模块）。 */
const props = defineProps<{ action?: string }>()

const columns: ColumnDef[] = [
  { prop: 'at', label: '时间', width: 160, slot: true },
  { prop: 'actor_name', label: '账号', width: 184, slot: true },
  { prop: 'actor_role', label: '角色', width: 136, slot: true },
  { prop: 'action_label', label: '操作', width: 200 },
  { prop: 'summary', label: '对象', minWidth: 320 },
  { prop: 'ip', label: '来源 IP', width: 152, slot: true },
  { prop: 'ops', label: '详情', width: 96, align: 'right', fixed: 'right', slot: true, tooltip: false },
]
const wide = useWide()
/** 正在填的条件；used 是点“查询”那一刻的，翻页时按它查。 */
const filter = ref({ ...blank(), action: props.action ?? '' })
const detail = ref<InstanceType<typeof LogDetail>>()
const used = ref<AuditLogQuery>({})
const { rows, page, hasNext, loading, failed, first, next, prev } = useCursorPages<AuditLogEntry>(
  (cursor) => listLogs({ ...used.value, cursor }),
  (e) => failResult(reasonOf(e, { 'ip.invalid': '来源 IP 要写完整，例如 10.10.20.21' })),
)
function search(): void {
  used.value = { ...toQuery(filter.value), limit: wide.value ? 50 : 20 }
  void first()
}
onMounted(search)
function searchBy(f: Filter): void {
  filter.value = f
  search()
}

const conditions = computed(() => ({ ...used.value, limit: undefined }))
const recent = computed(() => onlyRecent(conditions.value))
const sub = computed(() => (!failed.value && page.value === 1 && !hasNext.value && rows.value.length ? `共 ${rows.value.length} 条` : ''))
const empty = computed(() => {
  if (failed.value) return '操作日志没有取到，请点“查询”重试'
  if (recent.value) return '最近 30 天没有符合条件的操作日志，要查更早的请选上时间'
  return filtered(conditions.value) ? '没有符合条件的操作日志' : '还没有操作日志'
})
const iconOf = (r: AuditLogEntry): (typeof NOT_PEOPLE)[keyof typeof NOT_PEOPLE] | 'users' | undefined =>
  NOT_PEOPLE[r.actor_role as keyof typeof NOT_PEOPLE] ?? (r.actor_id ? undefined : 'users') // 没有登录的人
</script>

<template>
  <AdminPage
    title="操作日志"
    desc="按账号、操作和时间查询谁在什么时候做过什么，核对日志有没有被改动过。"
  >
    <NoteBar>
      操作日志只能追加，不能修改或删除：管理员的全部修改、查看个人信息的操作和自动任务都记录在这里，不含消息正文和文件内容。你的每一次查询也会记一条。
    </NoteBar>
    <ChainCard />
    <LogFilter
      v-model="filter"
      :loading="loading"
      @search="search"
    />
    <AdminCard
      title="操作日志"
      :sub="sub"
    >
      <AdminTable
        :columns="columns"
        :rows="rows"
        :loading="loading"
        :empty-text="empty"
      >
        <template #cell-at="{ row }">
          <span class="soft">{{ dayTime(row.at) }}</span>
        </template>
        <template #cell-actor_name="{ row }">
          <PersonCell
            :name="row.actor_name"
            :icon="iconOf(row)"
          />
        </template>
        <template #cell-actor_role="{ row }">
          <span class="soft">{{ ROLES[row.actor_role] ?? row.actor_role }}</span>
        </template>
        <template #cell-ip="{ row }">
          <span class="soft">{{ row.ip || '—' }}</span>
        </template>
        <template #cell-ops="{ row }">
          <el-button
            link
            type="primary"
            @click="detail?.show(row)"
          >
            查看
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
          />{{ recent ? '只填关键词时只查最近 30 天，要查更早的请选上时间。' : '按时间从新到旧排列。超过保留期、已经清理的日志查不到。' }}
        </CursorPagination>
      </template>
    </AdminCard>
    <LogDetail
      ref="detail"
      @actor="(e) => searchBy(byActor(e))"
      @target="(e) => searchBy(byTarget(e))"
    />
  </AdminPage>
</template>

<style scoped>
.soft { color: var(--ink2); }
</style>
