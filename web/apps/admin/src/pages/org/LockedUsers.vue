<script setup lang="ts">
/** 已锁定账号（原型 AdminDevices 最下面的卡片）：连续输错密码锁定的账号，可以立即解锁或重置密码。 */
import type { AdminLockedUser } from '@im/protocol'
import { computed, onMounted, ref } from 'vue'
import { useAuthStore } from '../../auth'
import { listLocked } from '../../api/devices'
import { resetPassword, unlockUser } from '../../api/org'
import MenuIcon from '../../components/MenuIcon.vue'
import { AdminCard, AdminTable, StatusTag, confirmDanger, failResult, okResult, type ColumnDef } from '../../components/common'
import { shortTime } from '../../format'
import { USER_SOURCES } from './labels'
import { guardPasswords } from './leave'
import { wipeFirst } from './limits'
import PasswordDialog from './PasswordDialog.vue'
import PersonCell from './PersonCell.vue'

const columns: ColumnDef[] = [
  { prop: 'user', label: '账号', minWidth: 200, slot: true },
  { prop: 'source', label: '来源', width: 120, slot: true },
  { prop: 'locked_at', label: '锁定时间', width: 264, slot: true },
  { prop: 'ip', label: '来源 IP', width: 152, slot: true },
  { prop: 'failed_count', label: '原因', width: 136, slot: true },
  { prop: 'ops', label: '操作', width: 208, align: 'right', fixed: 'right', slot: true, tooltip: false },
]
const auth = useAuthStore()
const rows = ref<AdminLockedUser[]>([])
/** 这次取到列表以后解锁的账号。 */
const opened = ref(new Set<number>())
const loading = ref(false)
const failed = ref(false)
const passwords = ref<InstanceType<typeof PasswordDialog>>()
/** 正在重置密码。 */
const resetting = ref(false)
guardPasswords(() => !!(resetting.value || passwords.value?.visible))
const left = computed(() => rows.value.filter((r) => !opened.value.has(r.user.id)).length)
const sub = computed(() => (failed.value || !rows.value.length ? '' : left.value ? `${left.value} 个` : '全部已解锁'))

async function run(work: () => Promise<void>): Promise<boolean> {
  loading.value = true
  try {
    await work()
    return true
  } catch (e) {
    failResult(e)
    return false
  } finally {
    loading.value = false
  }
}
async function load(): Promise<void> {
  failed.value = !(await run(async () => {
    rows.value = await listLocked()
    opened.value = new Set()
  }))
  if (failed.value) rows.value = []
}
onMounted(load)

/** 同一天自动解锁的只写时间。 */
function untilOf(r: AdminLockedUser): string {
  const [from, to] = [shortTime(r.locked_at).split(' '), shortTime(r.locked_until).split(' ')]
  return from[0] === to[0] ? to[1]! : to.join(' ')
}

const unlock = (r: AdminLockedUser): Promise<unknown> => run(async () => {
  await unlockUser(r.user.id)
  opened.value.add(r.user.id)
  okResult(`已解锁${r.user.display_name}的账号`)
})

/** 内置管理员的密码不能在后台重置；重置自己的会让自己立即下线，来不及看新密码。 */
const canReset = (r: AdminLockedUser): boolean => r.source !== 'builtin' && r.user.id !== auth.identity?.id
async function reset(r: AdminLockedUser): Promise<void> {
  if (!(await confirmDanger(`重置${r.user.display_name}（${r.username}）的密码？`, { title: '重置密码', detail: ['同时解除锁定。此人的全部终端立即下线，要用新密码重新登录。', wipeFirst(true, '重置')], confirmText: '重置密码' }))) return
  resetting.value = true
  await run(async () => {
    const res = await resetPassword(r.user.id)
    opened.value.add(r.user.id)
    passwords.value?.show(`已重置${r.user.display_name}的密码`, [{ id: r.user.id, name: r.user.display_name, username: r.username, password: res.initial_password }])
  })
  resetting.value = false
}
</script>

<template>
  <AdminCard
    title="已锁定账号"
    :sub="sub"
  >
    <template #head>
      <el-button
        :disabled="loading"
        @click="load"
      >
        刷新
      </el-button>
    </template>
    <AdminTable
      :columns="columns"
      :rows="rows.map((r) => ({ ...r, id: r.user.id }))"
      :loading="loading"
      :empty-text="failed ? '已锁定的账号没有取到，请点“刷新”重试' : '没有锁定的账号'"
    >
      <template #cell-user="{ row }">
        <span class="who"><PersonCell
          :name="row.user.display_name"
          :builtin="row.source === 'builtin'"
        /><small>{{ row.username }}</small></span>
      </template>
      <template #cell-source="{ row }">
        <span class="soft">{{ USER_SOURCES[row.source] ?? row.source }}</span>
      </template>
      <template #cell-locked_at="{ row }">
        {{ shortTime(row.locked_at) }}<small v-if="!opened.has(row.id)">{{ untilOf(row) }} 自动解锁</small>
      </template>
      <template #cell-ip="{ row }">
        <span class="soft">{{ row.ip || '—' }}</span>
      </template>
      <template #cell-failed_count="{ row }">
        连续 {{ row.failed_count }} 次输错
      </template>
      <template #cell-ops="{ row }">
        <StatusTag
          v-if="opened.has(row.id)"
          kind="ok"
          text="已解锁"
        />
        <template v-else>
          <el-button
            link
            type="primary"
            :disabled="loading"
            @click="unlock(row)"
          >
            <MenuIcon
              name="unlock"
              :size="14"
            />立即解锁
          </el-button>
          <el-button
            v-if="canReset(row)"
            link
            type="primary"
            :disabled="loading"
            @click="reset(row)"
          >
            重置密码
          </el-button>
        </template>
      </template>
    </AdminTable>
    <PasswordDialog ref="passwords" />
  </AdminCard>
</template>

<style scoped>
.who { display: flex; align-items: center; }
.soft { color: var(--ink2); }
small { margin-left: 8px; font-size: 12px; color: var(--ink3); }
</style>
