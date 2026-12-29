<script setup lang="ts">
/** 人员列表卡片（原型 AdminUsers 右栏）：按左边选中的部门（含下级）列出，可按关键词、状态筛选。 */
import type { AdminUser } from '@im/protocol'
import { computed, reactive, ref, watch } from 'vue'
import { useAuthStore } from '../../auth'
import { fieldErrors } from '../../api/http'
import { listUsers } from '../../api/org'
import MenuIcon from '../../components/MenuIcon.vue'
import { AdminCard, AdminTable, StatusTag, TablePagination, failResult, type ColumnDef } from '../../components/common'
import { shortTime } from '../../format'
import { useWide } from '../../useWide'
import { USER_SOURCES, USER_STATES, userState } from './labels'
import PersonCell from './PersonCell.vue'
import type { Blocked, UserAction } from './limits'
import UserMenu from './UserMenu.vue'
import type { DeptStore } from './useDepts'

const props = defineProps<{ store: DeptStore; deptId: number; blocked: Blocked }>()
const emit = defineEmits<{ edit: [user: AdminUser]; action: [action: UserAction, users: AdminUser[]]; export: [users: AdminUser[]]; deptGone: [] }>()

const auth = useAuthStore()
const wide = useWide()
const query = reactive({ q: '', state: '', source: '', joined: null as [string, string] | null })
const rows = ref<AdminUser[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = computed(() => (wide.value ? 20 : 10))
const loading = ref(false)
/** 这次没有取到。 */
const failed = ref(false)
const picked = ref<AdminUser[]>([])
const table = ref<{ clearSelection: () => void }>()

const columns = computed<ColumnDef[]>(() => {
  const extra = (cols: ColumnDef[]): ColumnDef[] => (wide.value ? cols : [])
  return [
    { prop: 'display_name', label: '姓名', width: 168, slot: true },
    { prop: 'employee_no', label: '工号', width: 144, slot: true },
    { prop: 'depts', label: '部门', minWidth: 160, slot: true },
    { prop: 'title', label: '职务', width: 132, slot: true },
    ...extra([
      { prop: 'phone', label: '手机号', width: 148 },
      { prop: 'email', label: '邮箱', width: 224 },
      { prop: 'joined_on', label: '入职日期', width: 116 },
    ]),
    { prop: 'source', label: '账号来源', width: 116, slot: true },
    { prop: 'state', label: '状态', width: 150, slot: true },
    ...extra([{ prop: 'last_login_at', label: '最近登录', width: 148, align: 'right', slot: true }]),
    { prop: 'ops', label: '操作', width: 120, align: 'right', fixed: 'right', slot: true, tooltip: false },
  ]
})

/** 系统管理员选中最上级部门就是看全部的人：不按部门筛选，没有部门的内置管理员才在里面。 */
const everyone = computed(() => auth.isSysadmin && props.store.byId.value.has(props.deptId) && !props.store.byId.value.get(props.deptId)!.parent_id)
/** 当前筛选条件；导出用同一份，导出的就是看到的这些人。只有宽屏才有的筛选，窗口变窄后不再生效。 */
const filters = computed(() => ({
  dept_id: everyone.value ? undefined : props.deptId,
  q: query.q.trim() || undefined,
  state: query.state || undefined,
  source: (wide.value && query.source) || undefined,
  joined_from: wide.value ? query.joined?.[0] : undefined,
  joined_to: wide.value ? query.joined?.[1] : undefined,
}))

let latest = 0
async function load(): Promise<void> {
  const seq = ++latest
  loading.value = true
  try {
    const res = await listUsers({ ...filters.value, page: page.value, page_size: pageSize.value })
    if (seq !== latest) return // 已经换了条件，旧的结果不要
    failed.value = false
    rows.value = res.items
    total.value = res.total
    // 最后一页的人都不在了（调走、改了状态）：退回还有人的那一页
    const last = Math.max(1, Math.ceil(res.total / pageSize.value))
    if (page.value > last) {
      page.value = last
      await load()
    }
  } catch (e) {
    if (seq !== latest) return
    // 标题已经是新部门：上一个部门的人不能留在下面
    failed.value = true
    rows.value = []
    const gone = 'dept_id' in fieldErrors(e)
    failResult(gone ? '这个部门已被删除，已重新取部门' : e)
    if (gone) emit('deptGone')
  } finally {
    if (seq === latest) loading.value = false
  }
}

watch([filters, pageSize], () => {
  page.value = 1
  void load()
}, { immediate: true })

const deptNames = (u: AdminUser): string => u.depts.map((d) => props.store.path(d.dept_id)).join('、') || '—'
/** 主部门的职务；内置管理员没有职务。 */
const titleOf = (u: AdminUser): string => u.depts.find((d) => d.primary)?.title || (u.builtin ? '内置管理员' : '—')

defineExpose({ load, filters, rows })
</script>

<template>
  <AdminCard
    :title="store.byId.value.get(deptId)?.name ?? '人员'"
    :sub="failed ? '' : `${total} 人 · 含下级部门${query.state ? '' : everyone ? '、已禁用的和内置管理员' : '和已禁用的'}`"
    aria-label="人员列表"
    :selecting="picked.length > 0"
  >
    <template #toolbar>
      <span class="picked">已选 <b>{{ picked.length }}</b> 人</span>
      <el-button @click="emit('action', 'move', picked)">
        <MenuIcon
          name="swap"
          :size="16"
        />调整部门
      </el-button>
      <el-button @click="emit('export', picked)">
        <MenuIcon
          name="download"
          :size="16"
        />导出所选
      </el-button>
      <el-button
        v-if="wide"
        @click="emit('action', 'reset', picked)"
      >
        <MenuIcon
          name="key"
          :size="16"
        />重置密码
      </el-button>
      <el-button
        type="danger"
        plain
        @click="emit('action', 'disable', picked)"
      >
        禁用账号
      </el-button>
      <span style="flex: 1" />
      <el-button
        text
        @click="table?.clearSelection()"
      >
        取消选择
      </el-button>
    </template>
    <template #head>
      <el-input
        v-model.lazy="query.q"
        class="search"
        placeholder="姓名、工号、手机号"
        aria-label="搜索人员"
        maxlength="100"
        clearable
        @clear="query.q = ''"
      >
        <template #prefix>
          <MenuIcon
            name="search"
            :size="16"
          />
        </template>
      </el-input>
      <el-select
        v-model="query.state"
        class="state"
        placeholder="全部状态"
        :empty-values="[null, undefined]"
        aria-label="状态"
      >
        <el-option
          label="全部状态"
          value=""
        />
        <el-option
          v-for="(s, key) in USER_STATES"
          :key="key"
          :label="s.text"
          :value="key"
        />
      </el-select>
      <template v-if="wide">
        <el-select
          v-model="query.source"
          style="width: 144px"
          placeholder="全部账号来源"
          :empty-values="[null, undefined]"
          aria-label="账号来源"
        >
          <el-option
            label="全部账号来源"
            value=""
          />
          <el-option
            v-for="(text, key) in USER_SOURCES"
            :key="key"
            :label="text"
            :value="key"
          />
        </el-select>
        <el-date-picker
          v-model="query.joined"
          style="flex: none; width: 260px"
          type="daterange"
          value-format="YYYY-MM-DD"
          start-placeholder="入职开始日期"
          end-placeholder="入职结束日期"
        />
      </template>
    </template>

    <AdminTable
      ref="table"
      selectable
      :columns="columns"
      :rows="rows"
      :loading="loading"
      :empty-text="failed ? '没有取到人员' : '没有符合条件的人员'"
      @select="(users) => (picked = users)"
    >
      <template
        v-if="failed && !loading"
        #actions
      >
        <div class="retry">
          <el-button @click="load">
            重新加载
          </el-button>
        </div>
      </template>
      <template #cell-display_name="{ row }">
        <PersonCell
          :name="row.display_name"
          :builtin="row.builtin"
        />
      </template>
      <template #cell-employee_no="{ row }">
        <span class="soft">{{ row.employee_no || '—' }}</span>
      </template>
      <template #cell-depts="{ row }">
        {{ deptNames(row) }}
      </template>
      <template #cell-title="{ row }">
        {{ titleOf(row) }}
      </template>
      <template #cell-source="{ row }">
        <span class="soft">{{ USER_SOURCES[row.source] ?? row.source }}</span>
      </template>
      <template #cell-state="{ row }">
        <StatusTag v-bind="userState(row)" />
      </template>
      <template #cell-last_login_at="{ row }">
        <span class="soft">{{ row.last_login_at ? shortTime(row.last_login_at) : '还没有登录过' }}</span>
      </template>
      <template #cell-ops="{ row }">
        <el-button
          link
          type="primary"
          @click="emit('edit', row)"
        >
          编辑
        </el-button>
        <UserMenu
          :user="row"
          :blocked="blocked"
          @action="(action) => emit('action', action, [row])"
        />
      </template>
    </AdminTable>

    <template #foot>
      <TablePagination
        v-model:page="page"
        :page-size="pageSize"
        :total="total"
        :failed="failed"
        unit="人"
        @change="load"
      >
        <MenuIcon
          name="info"
          :size="14"
        />人员离职时禁用账号：历史消息保留，其建立的群自动转交给群内其他管理员。
      </TablePagination>
    </template>
  </AdminCard>
</template>

<style scoped>
/* 窄窗口：和标题、状态下拉排得下一行 */
.search { width: 240px; }
.state { width: 128px; }
@media (max-width: 1439px) {
  .search { width: 188px; }
  .state { width: 108px; }
}
.retry { padding-bottom: 24px; text-align: center; }
.soft { color: var(--ink2); }
.picked { margin-right: 8px; font-size: 13px; line-height: 20px; color: var(--ink2); }
.picked b { color: var(--link); }
</style>
