<script setup lang="ts">
/**
 * 全部空间：调整单个空间的容量、删除无人管理的空间（接口 docs/api/http/spaces.md；原型 AdminSystem 只画了默认容量）。
 * 和终端列表一样，做完后在原来的行上写结果，不自动重新取整个列表：行的位置不会变，不容易点错下一个。
 */
import { ApiError } from '@im/core'
import type { Space } from '@im/protocol'
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { deleteSpace, findSpace, listSpaces, setQuota } from '../../api/spaces'
import MenuIcon from '../../components/MenuIcon.vue'
import { AdminCard, AdminTable, StatusTag, UnitInput, confirmDanger, failResult, okResult, type ColumnDef } from '../../components/common'
import { fileSize, fullTime } from '../../format'
import { QUOTA_MAX } from './messageSettings'
import { useDepts } from './useDepts'

const GB = 1024 ** 3
const PAGE = 20
const KINDS: Record<string, string> = { dept: '部门空间', group: '群空间', personal: '个人空间' }
const STATES: Record<string, string> = { active: '正常', group_dissolved: '群已解散', owner_disabled: '主人已禁用', dept_deleted: '部门已删除' }
/** 删除以前说清楚现在谁还能看到里面的文件。 */
const LOST: Record<string, string> = {
  group_dissolved: '群已解散，原群主现在还能浏览和下载里面的文件，删除后就不能了。',
  owner_disabled: '主人已禁用，现在没有人能看到里面的文件；以后恢复这个账号，文件也找不回来。',
  dept_deleted: '部门已删除，现在没有人能看到里面的文件。',
}
const columns: ColumnDef[] = [
  { prop: 'name', label: '空间', minWidth: 280, slot: true },
  { prop: 'kind', label: '类型', width: 112, slot: true },
  { prop: 'member_count', label: '成员', width: 88, slot: true },
  { prop: 'used_bytes', label: '已用 / 容量', width: 264, slot: true },
  { prop: 'state', label: '状态', width: 136, slot: true },
  { prop: 'created_at', label: '建立时间', width: 160, slot: true },
  { prop: 'ops', label: '操作', width: 176, align: 'right', fixed: 'right', slot: true, tooltip: false },
]

const depts = useDepts()
const query = reactive({ q: '', kind: '', state: '' })
const filters = computed(() => ({ keyword: query.q.trim() || undefined, kind: query.kind || undefined, state: query.state || undefined }))
const rows = ref<Space[]>([])
/** 下一页的游标；空的就是没有更多了。 */
const next = ref('')
const loading = ref(false)
const failed = ref(false)
/** 正在操作的空间；一次只做一个。 */
const busy = ref(0)
/** 已经删掉的，留在原来的行上。 */
const gone = ref(new Set<number>())

let latest = 0
async function load(more = false): Promise<void> {
  const seq = ++latest
  loading.value = true
  try {
    const res = await listSpaces({ ...filters.value, limit: PAGE, cursor: more ? next.value : undefined })
    if (seq !== latest) return // 已经换了条件，旧的结果不要
    failed.value = false
    // 按已用比例排序，翻页途中调过容量的可能再出现一次
    const had = new Set(more ? res.items.map((s) => s.id) : [])
    rows.value = [...(more ? rows.value.filter((s) => !had.has(s.id)) : []), ...res.items]
    next.value = res.next_cursor ?? ''
  } catch (e) {
    if (seq !== latest) return
    if (!more) {
      failed.value = true
      rows.value = []
      next.value = ''
    }
    failResult(e)
  } finally {
    if (seq === latest) loading.value = false
  }
}
watch(filters, () => load(), { immediate: true })
onMounted(depts.load) // 只用来显示上级部门，没取到就不显示

/** 用来区分同名的：个人空间写工号，部门空间写各级上级；群空间、部门已删除的写空间编号，和操作日志里的对得上。 */
function mark(s: Space): string {
  if (s.owner_username) return s.owner_username
  const dept = s.dept && depts.byId.value.get(s.dept.id)
  if (dept) return dept.parent_id && depts.path(dept.id) !== dept.name ? depts.path(dept.id) : ''
  return s.kind === 'dept' && s.state === 'active' ? '' : `空间编号 ${s.id}` // 部门树没取到时不写
}
const nameOf = (s: Space): string => `“${s.name}”${mark(s) ? `（${mark(s)}）` : ''}`
const full = (s: Space): boolean => s.used_bytes >= s.quota_bytes
function percent(s: Space): string {
  const n = (s.used_bytes / s.quota_bytes) * 100
  return n > 0 && n < 1 ? '不到 1%' : `${Math.floor(n)}%`
}

/** 返回要不要收起弹窗：没连上这类失败、work 返回 false 时留着，可以再点一次。 */
async function run(s: Space, work: () => Promise<unknown>): Promise<boolean> {
  busy.value = s.id
  try {
    return (await work()) !== false
  } catch (e) {
    if (e instanceof ApiError && e.status === 404) gone.value.add(s.id) // 别人刚删掉
    if (e instanceof ApiError && e.status === 409) replace({ ...(rows.value.find((r) => r.id === s.id) ?? s), state: 'active' }) // 账号刚恢复
    failResult(e)
    return gone.value.has(s.id)
  } finally {
    busy.value = 0
  }
}
const replace = (s: Space): void => void (rows.value = rows.value.map((r) => (r.id === s.id ? s : r)))

/** 正在调容量的空间；gb 是填的数。 */
const editing = ref<Space>()
const visible = ref(false)
const gb = ref(1)
/** 清空的时候先是空的；没有改也不用保存。 */
const changed = computed(() => !!editing.value && !!gb.value && gb.value * GB !== editing.value.quota_bytes)
/** 列表可能是很久以前取的：调容量、删除之前都取这个空间最新的，写到这一行。 */
async function latestOf(s: Space): Promise<Space | undefined> {
  const now = await findSpace(s)
  if (now) replace(now)
  else failResult(`没有找到${nameOf(s)}，可能刚改了名或被删除，请点“刷新”重新取列表`)
  return now
}
/** 同时写到调容量的弹窗里。 */
async function fresh(s: Space): Promise<Space | undefined> {
  const now = await latestOf(s)
  if (now) editing.value = now
  else visible.value = false
  return now
}
const edit = (s: Space): Promise<unknown> => run(s, async () => {
  const now = await fresh(s)
  if (!now) return
  gb.value = Math.max(1, Math.round(now.quota_bytes / GB))
  visible.value = true
})
/** 提交前核对：容量刚被别人改过就不提交，换成最新的让人看过再说。 */
async function check(): Promise<Space | undefined> {
  const was = editing.value!
  const now = await fresh(was)
  if (!now || now.quota_bytes === was.quota_bytes) return now
  failResult(`容量刚被别人改过，现在是 ${fileSize(now.quota_bytes)}，请核对后再调整`)
  return undefined
}
async function saveQuota(): Promise<void> {
  const bytes = gb.value * GB
  const size = fileSize(bytes)
  const close = await run(editing.value!, async () => {
    const s = await check()
    if (!s) return false
    if (bytes <= s.used_bytes) {
      const detail = `已经用了 ${fileSize(s.used_bytes)}。已有的文件不受影响，但不能再上传，直到已用降到 ${size} 以下。`
      if (!(await confirmDanger(`把${nameOf(s)}的容量调到 ${size}？`, { title: '容量比已用的小', detail, confirmText: '仍然调整' }))) return false
      if (!(await check())) return false // 确认框可能开了很久
    }
    replace(await setQuota(s.id, bytes))
    okResult(`${nameOf(s)}的容量已调整为 ${size}`)
    return true
  })
  if (close) visible.value = false
}

/** 要删的空间现在的样子；没找到、又恢复使用了的返回空。 */
async function removable(s: Space): Promise<Space | undefined> {
  const now = await latestOf(s)
  if (now?.state !== 'active') return now
  failResult(`${nameOf(now)}已经恢复正常使用，不能删除`)
  return undefined
}
const remove = (row: Space): Promise<unknown> => run(row, async () => {
  const s = await removable(row)
  if (!s) return
  const detail = [
    `建立于 ${fullTime(s.created_at)}${s.kind === 'personal' ? '' : `，成员 ${s.member_count} 人`}。`,
    `里面的全部文件、历史版本和回收站（现在共 ${fileSize(s.used_bytes)}）从服务器删除，不能恢复。`,
    `${LOST[s.state] ?? ''}系统管理员看不到里面有什么，请先问清楚还有没有人需要。该操作会写入操作日志。`,
  ]
  if (!(await confirmDanger(`彻底删除${nameOf(s)}？`, { title: '删除空间', detail, confirmText: '彻底删除', typeInput: s.name }))) return
  const now = await removable(s) // 确认框可能开了很久
  if (!now) return
  if (now.used_bytes > s.used_bytes) return failResult(`${nameOf(now)}里又有了新的文件，现在共 ${fileSize(now.used_bytes)}，请核对后再删除`)
  await deleteSpace(s.id)
  gone.value.add(s.id)
  okResult(`已删除${nameOf(s)}`)
})
</script>

<template>
  <AdminCard title="全部空间">
    <template #head>
      <el-input
        v-model.lazy="query.q"
        style="width: 216px"
        placeholder="空间名称"
        aria-label="搜索空间"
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
        v-for="f in [{ key: 'kind', label: '空间类型', all: '全部类型', options: KINDS }, { key: 'state', label: '空间状态', all: '全部状态', options: STATES }] as const"
        :key="f.key"
        v-model="query[f.key]"
        style="width: 152px"
        :aria-label="f.label"
        :empty-values="[null, undefined]"
      >
        <el-option
          :label="f.all"
          value=""
        />
        <el-option
          v-for="(label, value) in f.options"
          :key="value"
          :label="label"
          :value="value"
        />
      </el-select>
      <el-button
        :disabled="loading || !!busy"
        @click="load()"
      >
        刷新
      </el-button>
    </template>
    <AdminTable
      :columns="columns"
      :rows="rows"
      :loading="loading"
      :empty-text="failed ? '空间没有取到，请点“刷新”重试' : '没有符合条件的空间'"
    >
      <template #cell-name="{ row }">
        <span
          class="name"
          :title="row.name"
        >{{ row.name }}<small v-if="mark(row)">{{ mark(row) }}</small></span>
      </template>
      <template #cell-kind="{ row }">
        <span class="soft">{{ KINDS[row.kind] ?? row.kind }}</span>
      </template>
      <template #cell-member_count="{ row }">
        <span class="soft">{{ row.kind === 'personal' ? '—' : `${row.member_count} 人` }}</span>
      </template>
      <template #cell-used_bytes="{ row }">
        <span class="used">{{ fileSize(row.used_bytes) }} / {{ fileSize(row.quota_bytes) }}<StatusTag
          v-if="full(row)"
          kind="bad"
          text="已满"
          :dot="false"
        /><small v-else>{{ percent(row) }}</small></span>
      </template>
      <template #cell-state="{ row }">
        <StatusTag
          v-if="gone.has(row.id)"
          text="已删除"
        />
        <StatusTag
          v-else
          :kind="row.state === 'active' ? 'ok' : 'neutral'"
          :text="STATES[row.state] ?? row.state"
        />
      </template>
      <template #cell-created_at="{ row }">
        <span class="soft">{{ fullTime(row.created_at) }}</span>
      </template>
      <template #cell-ops="{ row }">
        <template v-if="!gone.has(row.id)">
          <el-button
            link
            type="primary"
            :disabled="!!busy || loading"
            @click="edit(row)"
          >
            调整容量
          </el-button>
          <el-button
            v-if="row.state !== 'active'"
            link
            type="danger"
            :disabled="!!busy || loading"
            @click="remove(row)"
          >
            删除
          </el-button>
        </template>
      </template>
    </AdminTable>
    <template #foot>
      <p class="note">
        <MenuIcon
          name="info"
          :size="14"
        />按已用比例从高到低排列。在这里调整马上生效，不用点“保存设置”；已用包括历史版本和回收站里的文件。只有无人管理的空间才能删除。
      </p>
      <el-button
        v-if="next"
        :disabled="loading || !!busy"
        @click="load(true)"
      >
        加载更多
      </el-button>
      <span
        v-else-if="rows.length"
        class="note"
      >共 {{ rows.filter((s) => !gone.has(s.id)).length }} 个</span>
    </template>
  </AdminCard>
  <el-dialog
    v-model="visible"
    title="调整容量"
    width="480px"
    align-center
    :close-on-click-modal="false"
    :before-close="(done: () => void) => busy || done()"
  >
    <template v-if="editing">
      <p class="target">
        {{ nameOf(editing) }}已用 {{ fileSize(editing.used_bytes) }}，现在的容量是 {{ fileSize(editing.quota_bytes) }}。
      </p>
      <UnitInput
        v-model="gb"
        :min="1"
        :max="QUOTA_MAX"
        unit="GB"
        label="新的容量（GB）"
        :disabled="!!busy"
      />
    </template>
    <template #footer>
      <el-button
        :disabled="!!busy"
        @click="visible = false"
      >
        取消
      </el-button>
      <el-button
        type="primary"
        :loading="!!busy"
        :disabled="!changed"
        @click="saveQuota"
      >
        调整
      </el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.name, .used { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.name small, .used small { margin-left: 8px; font-size: 12px; color: var(--ink3); }
.used .status-tag { margin-left: 8px; }
.soft { color: var(--ink2); }
.note { margin: 0; display: flex; align-items: center; gap: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); }
p.note { flex: 1; min-width: 0; }
.target { margin: 0 0 16px; font-size: 14px; line-height: 22px; color: var(--ink2); overflow-wrap: anywhere; }
</style>
