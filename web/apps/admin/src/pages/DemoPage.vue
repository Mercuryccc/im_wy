<script setup lang="ts">
/**
 * 示例页（后台框架交付项）：用到全部公共组件的参考实现。
 * 开发 A 做业务页面时照本页与 docs/design/后台页面写法.md 搭建；
 * 本页只演示组件用法，数据是写死的演示数据，不是业务功能。
 */
import { computed, reactive, ref } from 'vue'
import {
  AdminCard,
  AdminForm,
  AdminPage,
  AdminTable,
  FilterBar,
  StatusTag,
  TablePagination,
  confirmDanger,
  failResult,
  okResult,
  type ColumnDef,
} from '../components/common'

interface DemoUser extends Record<string, unknown> {
  id: number
  name: string
  username: string
  dept: string
  state: 'active' | 'locked' | 'disabled'
}

const users: DemoUser[] = [
  { id: 9, name: '王强', username: 'IT0021', dept: '信息技术部', state: 'active' },
  { id: 21, name: '李娜', username: 'IT0002', dept: '信息技术部', state: 'active' },
  { id: 17, name: '张伟', username: 'IT0012', dept: '信息技术部', state: 'locked' },
  { id: 31, name: '刘洋', username: 'IT0031', dept: '综合办公室', state: 'disabled' },
]

const columns: ColumnDef[] = [
  { prop: 'name', label: '姓名', width: 120 },
  { prop: 'username', label: '工号', width: 120 },
  { prop: 'dept', label: '部门', minWidth: 140 },
  { prop: 'state', label: '状态', width: 100, slot: true },
  { prop: 'ops', label: '操作', width: 160, slot: true },
]

const keyword = ref('')
const stateFilter = ref<'all' | 'active' | 'locked' | 'disabled'>('all')
const rows = computed(() =>
  users.filter(
    (u) =>
      (stateFilter.value === 'all' || u.state === stateFilter.value) &&
      (keyword.value === '' || u.name.includes(keyword.value) || u.username.includes(keyword.value)),
  ),
)

const page = ref(1)
const pageSize = 10

const stateText: Record<DemoUser['state'], { kind: 'ok' | 'bad' | 'neutral'; text: string }> = {
  active: { kind: 'ok', text: '正常' },
  locked: { kind: 'bad', text: '已锁定' },
  disabled: { kind: 'neutral', text: '已禁用' },
}

const form = reactive<Record<string, unknown>>({ name: '', username: '', dept: '信息技术部' })
const formRules = {
  name: [{ required: true, message: '请输入姓名', trigger: 'blur' }],
  username: [{ required: true, message: '请输入工号', trigger: 'blur' }],
}
const formLoading = ref(false)

async function onFormSubmit(): Promise<void> {
  formLoading.value = true
  try {
    await new Promise((r) => setTimeout(r, 300)) // 演示：真实页面在这里调接口
    okResult('保存成功（演示）')
  } catch (e) {
    failResult(e)
  } finally {
    formLoading.value = false
  }
}

async function onDisable(row: DemoUser): Promise<void> {
  // 危险操作：先二次确认；高危操作可用 typeInput 要求输入对象名
  if (!(await confirmDanger(`禁用 ${row.name}（${row.username}）的账号？`, {
    detail: '禁用后其全部终端立即下线，已建立的群转给群内其他管理员。',
    confirmText: '确认禁用',
  }))) return
  okResult(`已禁用 ${row.name}（演示）`)
}

function onFilterSubmit(): void {
  page.value = 1
  okResult('查询完成（演示：数据为写死的演示数据）')
}
function onFilterReset(): void {
  keyword.value = ''
  stateFilter.value = 'all'
}
</script>

<template>
  <AdminPage
    title="示例页：公共组件用法"
    desc="本页演示后台框架的全部公共组件（页面骨架/表格/筛选/分页/表单/二次确认/状态标签/结果提示）；数据为写死的演示数据，业务页面照 docs/design/后台页面写法.md 搭建。"
  >
    <template #actions>
      <el-button
        type="primary"
        @click="okResult('演示：新建入口')"
      >
        新建按钮位
      </el-button>
    </template>

    <FilterBar
      @submit="onFilterSubmit"
      @reset="onFilterReset"
    >
      <el-input
        v-model="keyword"
        placeholder="姓名 / 工号"
        style="width: 200px"
        clearable
      />
      <el-select
        v-model="stateFilter"
        style="width: 140px"
      >
        <el-option
          label="全部状态"
          value="all"
        />
        <el-option
          label="正常"
          value="active"
        />
        <el-option
          label="已锁定"
          value="locked"
        />
        <el-option
          label="已禁用"
          value="disabled"
        />
      </el-select>
    </FilterBar>

    <AdminCard>
      <AdminTable
        :columns="columns"
        :rows="rows"
        :loading="false"
        empty-text="没有符合条件的人员"
      >
        <template #cell-state="{ row }">
          <StatusTag
            :kind="stateText[(row as DemoUser).state].kind"
            :text="stateText[(row as DemoUser).state].text"
          />
        </template>
        <template #cell-ops="{ row }">
          <el-button
            link
            type="danger"
            @click="onDisable(row as DemoUser)"
          >
            禁用…
          </el-button>
        </template>
      </AdminTable>
      <template #foot>
        <TablePagination
          v-model:page="page"
          :page-size="pageSize"
          :total="rows.length"
          @change="() => {}"
        />
      </template>
    </AdminCard>

    <AdminPage
      title="表单示例"
      desc="危险操作（如禁用、重置密码）在页面的 submit 回调里先 confirmDanger 再调接口。"
    >
      <div class="form-card">
        <AdminForm
          :model="form"
          :rules="formRules"
          :loading="formLoading"
          submit-text="保存（演示）"
          @submit="onFormSubmit"
        >
          <el-form-item
            label="姓名"
            prop="name"
          >
            <el-input v-model="form.name" />
          </el-form-item>
          <el-form-item
            label="工号"
            prop="username"
          >
            <el-input v-model="form.username" />
          </el-form-item>
          <el-form-item label="部门">
            <el-input
              v-model="form.dept"
              disabled
            />
          </el-form-item>
        </AdminForm>
      </div>
    </AdminPage>
  </AdminPage>
</template>

<style scoped>
.form-card {
  background: var(--card); border: 1px solid var(--card-ln); border-radius: var(--r-card);
  padding: var(--s4); box-shadow: var(--card-sh); max-width: 560px;
}
</style>
