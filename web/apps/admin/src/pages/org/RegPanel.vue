<script setup lang="ts">
/**
 * 注册审核（原型 AdminUsers 的第二个页签；接口 docs/api/http/admin.md「注册审核」）。
 * 一次取回待审核的和近 30 天处理过的，分在两张卡片里；页签上的数字也用这次的结果，免得多查一次、多写一条日志。
 * 通过、拒绝都带上看到的版本：申请人刚改过、别人刚处理过时提示并刷新。
 */
import { ApiError } from '@im/core'
import type { AdminRegistration } from '@im/protocol'
import { computed, onMounted, ref } from 'vue'
import { useAuthStore } from '../../auth'
import { approveRegistration, listRegistrations, rejectRegistration } from '../../api/org'
import MenuIcon from '../../components/MenuIcon.vue'
import { AdminCard, AdminTable, StatusTag, TablePagination, failResult, okResult, type ColumnDef } from '../../components/common'
import { maskPhone, shortTime } from '../../format'
import { useWide } from '../../useWide'
import { platformName } from './labels'
import PersonCell from './PersonCell.vue'
import type { DeptStore } from './useDepts'

const props = defineProps<{ store: DeptStore }>()
const emit = defineEmits<{ approved: [] }>()

const PAGE_SIZE = 100
const auth = useAuthStore()
const wide = useWide()
const items = ref<AdminRegistration[]>([])
const total = ref(0)
const pendingCount = ref<number>()
const page = ref(1)
const loading = ref(false)
/** 这次没有取到。 */
const failed = ref(false)
/** 正在处理的申请。 */
const busy = ref(0)
const rejecting = ref<AdminRegistration>()
const reason = ref('')

const pending = computed(() => items.value.filter((r) => r.status === 'pending'))
const handled = computed(() => items.value.filter((r) => r.status !== 'pending'))
const deptOf = (r: AdminRegistration): string => (props.store.byId.value.has(r.dept.id) ? props.store.path(r.dept.id) : r.dept.name)

const pendingColumns = computed<ColumnDef[]>(() => [
  { prop: 'name', label: '姓名', width: 168, slot: true },
  { prop: 'dept', label: '申请部门', width: 220, slot: true },
  { prop: 'title', label: '职务', width: 132, slot: true },
  { prop: 'phone', label: '手机号', width: 148, slot: true },
  { prop: 'username', label: '工号', width: 128 },
  ...(wide.value ? [{ prop: 'platform', label: '注册终端', width: 240, slot: true }] : []),
  { prop: 'submitted_at', label: '提交时间', width: 128, slot: true },
  { prop: 'note', label: '申请说明', minWidth: 160, slot: true },
  { prop: 'ops', label: '操作', width: 136, align: 'right', fixed: 'right', slot: true, tooltip: false },
])
const handledColumns: ColumnDef[] = [
  { prop: 'name', label: '姓名', width: 168, slot: true },
  { prop: 'dept', label: '申请部门', width: 240, slot: true },
  { prop: 'title', label: '职务', width: 132, slot: true },
  { prop: 'status', label: '结果', width: 120, slot: true },
  { prop: 'reviewer', label: '处理人', width: 120, slot: true },
  { prop: 'reviewed_at', label: '处理时间', width: 128, slot: true },
  { prop: 'reject_reason', label: '说明', minWidth: 160, slot: true },
]

const known = computed(() => !failed.value && pendingCount.value !== undefined)
/** 没有取到，或这一页没有、别的页有的时候，不能说“没有”。 */
const pendingEmpty = computed(() => (failed.value ? '没有取到注册申请' : pendingCount.value ? '待审核的申请在前面的页，请往前翻' : '没有待审核的申请'))
const handledEmpty = computed(() => (failed.value ? '没有取到注册申请' : total.value > (pendingCount.value ?? 0) ? '处理过的在后面的页，请往后翻' : '近 30 天没有处理过申请'))

let latest = 0
async function load(): Promise<void> {
  const seq = ++latest
  loading.value = true
  try {
    const res = await listRegistrations({ page: page.value, page_size: PAGE_SIZE })
    if (seq !== latest) return
    const last = Math.max(1, Math.ceil(res.total / PAGE_SIZE))
    if (page.value > last) {
      page.value = last
      return await load()
    }
    failed.value = false
    items.value = res.items
    total.value = res.total
    pendingCount.value = res.pending_count
  } catch (e) {
    if (seq !== latest) return
    // 不留上一页的内容，免得和页码对不上
    failed.value = true
    items.value = []
    failResult(e)
  } finally {
    if (seq === latest) loading.value = false
  }
}
onMounted(load)

async function review(r: AdminRegistration, work: () => Promise<unknown>, done: string): Promise<boolean> {
  busy.value = r.id
  try {
    await work()
    okResult(done)
    await load()
    return true
  } catch (e) {
    failResult(e)
    // 别人处理过、申请人改过或申请没有了：换成最新的内容再看
    const stale = e instanceof ApiError && ['registration_reviewed', 'not_found'].includes(e.code)
    if (stale) await load()
    return stale
  } finally {
    busy.value = 0
  }
}

async function approve(r: AdminRegistration): Promise<void> {
  if (await review(r, () => approveRegistration(r.id, r.version), `已通过${r.name}的申请，账号已开通`)) emit('approved')
}

function startReject(r: AdminRegistration): void {
  rejecting.value = r
  reason.value = ''
}

async function reject(): Promise<void> {
  const r = rejecting.value
  if (r && (await review(r, () => rejectRegistration(r.id, r.version, reason.value.trim()), `已拒绝${r.name}的申请`))) rejecting.value = undefined
}

defineExpose({ pendingCount })
</script>

<template>
  <div class="panel">
    <AdminCard
      title="自助注册申请"
      :sub="!known ? '' : pendingCount ? `${pendingCount} 条待审核` : '没有待审核的申请'"
    >
      <template #head>
        <span class="tip"><MenuIcon
          name="info"
          :size="14"
        />通过后账号立即可登录，账号来源记为“自助注册”；未审核的账号不能登录。</span>
      </template>
      <AdminTable
        :columns="pendingColumns"
        :rows="pending"
        :loading="loading"
        :empty-text="pendingEmpty"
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
        <template #cell-name="{ row }">
          <PersonCell :name="row.name" />
        </template>
        <template #cell-dept="{ row }">
          {{ deptOf(row) }}
        </template>
        <template #cell-title="{ row }">
          {{ row.title || '—' }}
        </template>
        <template #cell-phone="{ row }">
          {{ maskPhone(row.phone) }}
        </template>
        <template #cell-platform="{ row }">
          <span class="soft">{{ platformName(row.platform) }} · {{ row.ip }}</span>
        </template>
        <template #cell-submitted_at="{ row }">
          <span class="soft">{{ shortTime(row.submitted_at) }}</span>
        </template>
        <template #cell-note="{ row }">
          {{ row.note || '—' }}
        </template>
        <template #cell-ops="{ row }">
          <el-button
            link
            type="primary"
            :disabled="!!busy"
            @click="approve(row)"
          >
            通过
          </el-button>
          <el-button
            link
            type="danger"
            :disabled="!!busy"
            @click="startReject(row)"
          >
            拒绝
          </el-button>
        </template>
      </AdminTable>
      <template #foot>
        <span class="tip"><MenuIcon
          name="info"
          :size="14"
        />审核时核对部门和职务；拒绝时可填写原因，审核结果写入操作日志。</span>
      </template>
    </AdminCard>

    <AdminCard
      title="最近处理"
      :sub="known ? `近 30 天 · ${total - (pendingCount ?? 0)} 条` : '近 30 天'"
    >
      <template
        v-if="auth.isSysadmin"
        #head
      >
        <router-link
          to="/oplog"
          class="link"
        >
          查看操作日志
        </router-link>
      </template>
      <AdminTable
        :columns="handledColumns"
        :rows="handled"
        :loading="loading"
        :empty-text="handledEmpty"
      >
        <template #cell-name="{ row }">
          <PersonCell :name="row.name" />
        </template>
        <template #cell-dept="{ row }">
          {{ deptOf(row) }}
        </template>
        <template #cell-title="{ row }">
          {{ row.title || '—' }}
        </template>
        <template #cell-status="{ row }">
          <StatusTag v-bind="row.status === 'approved' ? { kind: 'ok', text: '已通过' } : { kind: 'neutral', text: '已拒绝' }" />
        </template>
        <template #cell-reviewer="{ row }">
          {{ row.reviewer?.display_name ?? '—' }}
        </template>
        <template #cell-reviewed_at="{ row }">
          <span class="soft">{{ shortTime(row.reviewed_at) }}</span>
        </template>
        <template #cell-reject_reason="{ row }">
          <span class="soft">{{ row.reject_reason || '—' }}</span>
        </template>
      </AdminTable>
    </AdminCard>
    <TablePagination
      v-if="total > PAGE_SIZE"
      v-model:page="page"
      :page-size="PAGE_SIZE"
      :total="total"
      @change="load"
    >
      待审核的排在最前面，翻页时上面两张表一起换。
    </TablePagination>

    <el-dialog
      :model-value="!!rejecting"
      title="拒绝注册申请"
      width="480px"
      align-center
      append-to-body
      destroy-on-close
      :close-on-click-modal="false"
      :before-close="(done: () => void) => !!busy || done()"
      @update:model-value="rejecting = undefined"
    >
      <template v-if="rejecting">
        <PersonCell
          :name="rejecting.name"
          :size="36"
          :sub="['申请 ' + deptOf(rejecting), rejecting.title, maskPhone(rejecting.phone)].filter(Boolean).join(' · ')"
        />
        <label class="field">拒绝原因（选填）<el-input
          v-model="reason"
          type="textarea"
          :disabled="!!busy"
          :rows="3"
          maxlength="200"
          placeholder="例如：部门信息不符，请先联系人事部核实"
        /></label>
        <p class="help">
          申请人再次登录时会看到这条原因；审核结果写入操作日志。
        </p>
      </template>
      <template #footer>
        <el-button
          :disabled="!!busy"
          @click="rejecting = undefined"
        >
          取消
        </el-button>
        <el-button
          type="danger"
          :loading="!!busy"
          @click="reject"
        >
          拒绝申请
        </el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.panel { display: flex; flex-direction: column; gap: 24px; }
.tip { display: flex; align-items: center; gap: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); }
.retry { padding-bottom: 24px; text-align: center; }
.soft { color: var(--ink2); }
.link { padding: 0 8px; font-size: 13px; line-height: 28px; font-weight: 500; color: var(--link); text-decoration: none; }
.field { margin-top: 16px; display: flex; flex-direction: column; gap: 6px; font-size: 13px; line-height: 20px; color: var(--ink2); }
.help { margin: 6px 0 0; font-size: 12px; line-height: 18px; color: var(--ink3); }
</style>
