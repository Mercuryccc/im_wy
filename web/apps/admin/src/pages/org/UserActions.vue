<script setup lang="ts">
/**
 * 人员的账号操作，单人和批量共用：禁用、恢复、重置密码、解除锁定、设置角色、调整部门。
 * 先确认再执行；批量时做不了的人先挑出来说明，其余的逐个执行，没成功的列出原因。
 */
import type { AdminUser, AdminUserBatchResult } from '@im/protocol'
import { ElLoading } from 'element-plus'
import { computed, reactive, ref, watch } from 'vue'
import { useAuthStore } from '../../auth'
import { reasonOf } from '../../api/http'
import { batchUsers, disableUser, enableUser, getUser, resetPassword, setRoles, unlockUser } from '../../api/org'
import { ApiError } from '@im/core'
import { NoteBar, confirmDanger, failResult, okResult, showResult } from '../../components/common'
import DeptPicker from './DeptPicker.vue'
import { adminDepts, labelOf, namesOf, unmanagedNote, wipeFirst, type Blocked, type UserAction } from './limits'
import type { PasswordRow } from './PasswordDialog.vue'
import type { DeptStore } from './useDepts'

const props = defineProps<{ store: DeptStore; deptId: number; blocked: Blocked }>()
/** changed：接口返回了人员对象时带上。 */
const emit = defineEmits<{ changed: [user?: AdminUser]; passwords: [title: string, rows: PasswordRow[]] }>()

const auth = useAuthStore()
const mode = ref<'disable' | 'move' | 'roles'>()
const users = ref<AdminUser[]>([])
const skipped = ref<string[]>([])
const saving = ref(false)
/** 正在重置密码：新密码只在响应里出现一次，页面离开前要问（见 leave.ts）。 */
const resetting = ref(false)
const form = reactive({ reason: '', from: undefined as number | undefined, to: undefined as number | undefined, sysadmin: false, admins: [] as number[] })
const names = computed(() => namesOf(users.value))
const title = computed(() => ({ disable: '禁用账号', move: '调整部门', roles: `设置${names.value}的角色` })[mode.value ?? 'disable'])

/** 选中的人直接所在的部门；调整时从其中一个换到另一个。 */
const fromOptions = computed(() => {
  const count = new Map<number, number>()
  for (const d of users.value.flatMap((u) => u.depts)) if (props.store.byId.value.get(d.dept_id)?.managed) count.set(d.dept_id, (count.get(d.dept_id) ?? 0) + 1)
  return [...count].sort((a, b) => b[1] - a[1]).map(([id, n]) => ({ id, label: `${props.store.path(id)}（${n} 人）` }))
})
watch(() => form.from, (from) => {
  if (form.to === from) form.to = undefined
})
/** 部门树或人员换成最新的以后：选的部门已经没有了，就去掉或换一个。 */
function dropGone(): void {
  if (form.to && !props.store.byId.value.has(form.to)) form.to = undefined
  if (!fromOptions.value.some((o) => o.id === form.from)) form.from = fromOptions.value[0]?.id
}
watch(() => props.store.byId.value, dropGone)
/** 部门管理员把自己从所管部门调走，会当场失去管理权限，后面的人也调不成：不包含自己。 */
const stay = computed(() => (mode.value === 'move' && !auth.isSysadmin ? users.value.filter((u) => u.id === auth.identity?.id && adminDepts(u).includes(form.from ?? 0)) : []))
const moving = computed(() => users.value.filter((u) => u.depts.some((d) => d.dept_id === form.from) && !stay.value.includes(u)))
const losing = computed(() => moving.value.filter((u) => adminDepts(u).includes(form.from ?? 0)))
/** 做完以后哪些部门没有部门管理员了。 */
const unmanaged = computed(() => {
  if (mode.value === 'move') return unmanagedNote(props.store, losing.value, losing.value.length ? [form.from ?? 0] : [])
  return unmanagedNote(props.store, users.value, users.value.flatMap(adminDepts).filter((id) => mode.value === 'disable' || !form.admins.includes(id)))
})
const passed = computed(() => [...skipped.value, ...stay.value.map((u) => `${u.display_name}（自己，调走后会失去管理权限）`)])

const idsOf = (list: AdminUser[]): number[] => list.map((u) => u.id)

const REASONS = {
  'from_dept_id.not_found': '原部门已被删除，请刷新后重试',
  'to_dept_id.not_found': '新部门已被删除，请重新选择',
  'roles.not_direct_member': '此人已不在这个部门，请刷新后重试',
  'roles.dept_not_found': '有部门已被删除，请刷新后重试',
}
/**
 * 一次只做一件。没有弹窗的操作传 busy：整页盖住并写明在做什么，免得重复点。
 * work 返回 false：没有提交，弹窗留着让人核对。失败多半是列表旧了，或不知道做没做成：列表和部门树都重新取；被限流时不再多发请求。
 */
async function run(work: () => Promise<unknown>, busy = ''): Promise<void> {
  saving.value = true
  const mask = busy ? ElLoading.service({ text: busy }) : undefined
  try {
    if ((await work()) !== false) mode.value = undefined
  } catch (e) {
    failResult(reasonOf(e, REASONS))
    if (!(e instanceof ApiError && e.status === 429)) emit('changed')
  } finally {
    saving.value = false
    mask?.close()
  }
}

/** 批量的结果：全部成功提示一句，有没成功的列出每个人的原因。 */
function report(done: string, list: AdminUser[], items: AdminUserBatchResult[]): void {
  const failed = items.filter((i) => !i.ok)
  if (!failed.length) return okResult(`${done} ${items.length} 人`)
  const lines = failed.map((i) => `${labelOf(list.find((u) => u.id === i.user_id)!)}：${i.err?.msg ?? '没有成功'}`)
  showResult(`${done} ${items.length - failed.length} 人，${failed.length} 人没有成功`, lines)
}

const disable = (): Promise<void> => run(async () => {
  const list = users.value
  const [reason, who] = [form.reason.trim(), names.value]
  if (list.length === 1) {
    const res = await disableUser(list[0]!.id, reason)
    emit('changed', res.user)
    if (res.incomplete) return unfinished(list)
    const groups = [res.transferred_groups && `转交了 ${res.transferred_groups} 个群`, res.untransferred_groups && `${res.untransferred_groups} 个群里没有别人能接手，没有转交`].filter(Boolean)
    return okResult([`已禁用${who}的账号`, ...groups].join('，'))
  }
  const { items } = await batchUsers({ action: 'disable', user_ids: idsOf(list), reason })
  emit('changed')
  report('已禁用', list, items)
  unfinished(list.filter((u) => items.some((i) => i.user_id === u.id && i.incomplete)))
})

function unfinished(list: AdminUser[]): void {
  if (!list.length) return
  const detail = '点“接着做”再处理一次；也可以以后在这个人的“…”菜单里选“继续处理群和共享”。'
  void confirmDanger(`${namesOf(list)}的账号已经禁用，但转交群、收回文件夹共享没有做完。`, { title: '还没有做完', detail, confirmText: '接着做' }).then((ok) => (ok ? finish(list) : undefined))
}

async function askFinish(list: AdminUser[]): Promise<void> {
  const detail = '此人还担任群主的群转交给群内其他管理员，没删完的文件夹共享删除；以后恢复账号时都不会恢复。账号已经恢复的不处理。'
  if (await confirmDanger(`继续处理${namesOf(list)}的群和共享？`, { title: '继续处理群和共享', detail, confirmText: '继续处理' })) await finish(list)
}

/** 补做用的是禁用接口，对正常的账号会整个禁用一次：先看最新状态，已经恢复的不做。 */
const finish = (all: AdminUser[]): Promise<void> => run(async () => {
  const latest = await Promise.all(all.map((u) => getUser(u.id)))
  const list = latest.filter((u) => u.state === 'disabled')
  if (!list.length) {
    emit('changed')
    return failResult('账号已经恢复，没有处理')
  }
  const { items } = await batchUsers({ action: 'disable', user_ids: idsOf(list) })
  emit('changed')
  const left = list.filter((u) => items.some((i) => i.user_id === u.id && i.incomplete))
  if (left.length) return unfinished(left)
  if (items.every((i) => i.err?.code === 'conflict')) return okResult('群和共享都已处理完，没有要补做的')
  report('已处理完', list, items)
}, '正在处理群和共享…')

async function enable(u: AdminUser): Promise<void> {
  const detail = '可以用原来的密码登录，重新加入所属部门的部门群。禁用时撤销的管理角色、转走的群主、删除的文件夹共享都不恢复。'
  if (!(await confirmDanger(`恢复${labelOf(u)}的账号？`, { title: '恢复账号', detail, confirmText: '恢复账号', danger: false }))) return
  await run(async () => {
    emit('changed', await enableUser(u.id))
    okResult(`已恢复${u.display_name}的账号`)
  }, '正在恢复账号…')
}

async function reset(list: AdminUser[]): Promise<void> {
  const detail = [`${list.length > 1 ? '这些人' : '此人'}的全部终端立即下线，要用新密码重新登录。`, wipeFirst(auth.isSysadmin, '重置')]
  if (skipped.value.length) detail.push(`跳过：${skipped.value.join('、')}。`)
  if (!(await confirmDanger(`重置${namesOf(list)}的密码？`, { title: '重置密码', detail, confirmText: '重置密码' }))) return
  resetting.value = true
  await run(async () => {
    const row = (u: AdminUser): Omit<PasswordRow, 'password'> => ({ id: u.id, name: u.display_name, username: u.username })
    if (list.length === 1) {
      const res = await resetPassword(list[0]!.id)
      emit('passwords', `已重置${list[0]!.display_name}的密码`, [{ ...row(list[0]!), password: res.initial_password }])
    } else {
      const { items } = await batchUsers({ action: 'reset_password', user_ids: idsOf(list) })
      emit('passwords', `已重置 ${items.filter((i) => i.ok).length} 人的密码`, list.map((u) => {
        const res = items.find((i) => i.user_id === u.id)
        return { ...row(u), password: res?.initial_password ?? '', error: res?.err?.msg }
      }))
    }
    emit('changed')
  }, '正在重置密码…')
  resetting.value = false
}

/** 弹窗里写的：从哪个部门、调整谁、谁会失去角色、跳过谁。 */
const shown = (): string => [form.from, ...[moving.value, losing.value, stay.value].map((l) => idsOf(l).join())].join('|')
/** 取最新资料；已经被别人调出管理范围的（部门管理员看不到了）返回 undefined。 */
const fresh = (u: AdminUser): Promise<AdminUser | undefined> =>
  getUser(u.id).catch((e: unknown) => {
    if (e instanceof ApiError && [403, 404].includes(e.status)) return undefined
    throw e
  })
/** 列表可能是很久以前取的：提交前取这些人的最新资料，和弹窗里写的不一样就先让人核对。 */
const move = (): Promise<void> => run(async () => {
  const before = shown()
  const latest = new Map(await Promise.all(moving.value.map(async (u) => [u.id, await fresh(u)] as const)))
  users.value = users.value.flatMap((u) => (latest.has(u.id) ? (latest.get(u.id) ?? []) : u))
  dropGone()
  if (shown() !== before) {
    emit('changed')
    failResult('有人的部门或角色刚被别人改过，已换成最新的，请核对后再提交')
    return false
  }
  const [list, from, to] = [moving.value, form.from, form.to]
  if (!from || !to) return false
  const { items } = await batchUsers({ action: 'move_dept', user_ids: idsOf(list), from_dept_id: from, to_dept_id: to })
  emit('changed')
  report(`已调到${props.store.byId.value.get(to)?.name ?? '新部门'}`, list, items)
})

/** 角色和能选的部门。 */
const roleKey = (u: AdminUser): string => [...u.roles.map((r) => `${r.role} ${r.dept?.id ?? ''}`), ...u.depts.map((d) => d.dept_id)].sort().join()
function fillRoles(u: AdminUser): void {
  users.value = [u]
  Object.assign(form, { sysadmin: u.roles.some((r) => r.role === 'sysadmin'), admins: adminDepts(u) })
}

async function saveRoles(): Promise<void> {
  const old = users.value[0]!
  saving.value = true
  const u = await getUser(old.id).catch(failResult)
  saving.value = false
  if (!u) return
  // 角色是整体替换的：别人刚改过角色或部门，就换成最新的，核对后再保存
  if (roleKey(u) !== roleKey(old)) {
    fillRoles(u)
    emit('changed')
    return failResult('此人的部门或角色刚被别人改过，已换成最新的，请核对后再保存')
  }
  const was = u.roles.some((r) => r.role === 'sysadmin')
  const question = was ? `撤销${labelOf(u)}的系统管理员？` : `把${labelOf(u)}设为系统管理员？`
  const detail = was ? '保存后立即不能再管理系统设置和全部人员。' : '系统管理员能管理全部人员、部门和系统设置，包括禁用其他系统管理员。'
  if (was !== form.sysadmin && !(await confirmDanger(question, { title: was ? '撤销系统管理员' : '设为系统管理员', detail, confirmText: was ? '撤销' : '设为系统管理员' }))) return
  await run(async () => {
    const roles = [...(form.sysadmin ? [{ role: 'sysadmin' }] : []), ...form.admins.map((dept_id) => ({ role: 'dept_admin', dept_id }))]
    emit('changed', await setRoles(u.id, roles))
    okResult(`已保存${u.display_name}的角色`)
  })
}

async function unlock(u: AdminUser): Promise<void> {
  await run(async () => {
    await unlockUser(u.id)
    okResult(`已解除${u.display_name}的锁定`)
    emit('changed')
  }, '正在解除锁定…')
}

function start(action: UserAction, all: AdminUser[]): void {
  if (saving.value) return failResult('上一次操作还没有做完，请稍等')
  const list = all.filter((u) => !props.blocked(action, u))
  skipped.value = all.flatMap((u) => { const why = props.blocked(action, u); return why ? [`${u.display_name}（${why}）`] : [] })
  if (!list.length) return failResult(`不能对选中的人这样做：${skipped.value.join('、')}`)
  const first = list[0]!
  if (action === 'enable') return void enable(first)
  if (action === 'finish') return void askFinish(list)
  if (action === 'reset') return void reset(list)
  if (action === 'unlock') return void unlock(first)
  users.value = list
  Object.assign(form, { reason: '', to: undefined })
  if (action === 'roles') fillRoles(first)
  form.from = fromOptions.value.find((o) => o.id === props.deptId)?.id ?? fromOptions.value[0]?.id
  mode.value = action
}

const submit = (): Promise<void> => ({ disable, move, roles: saveRoles })[mode.value ?? 'disable']()
defineExpose({ start, resetting })
</script>

<template>
  <el-dialog
    :model-value="!!mode"
    :title="title"
    width="480px"
    align-center
    append-to-body
    destroy-on-close
    :close-on-click-modal="false"
    :before-close="(done: () => void) => saving || done()"
    @update:model-value="mode = undefined"
  >
    <template v-if="mode === 'disable'">
      <p class="lead">
        禁用{{ users.length === 1 ? labelOf(users[0]!) : names }}的账号？
      </p>
      <NoteBar kind="warn">
        禁用后不能登录，已登录的终端立即下线。历史消息保留，其建立的群自动转交给群内其他管理员，管理角色撤销，此人发出的和收到的文件夹共享删除；恢复账号时，群主、角色和共享都不会恢复。
      </NoteBar>
      <NoteBar
        kind="warn"
        class="more"
      >
        {{ wipeFirst(auth.isSysadmin, '禁用') }}
      </NoteBar>
      <NoteBar
        v-if="unmanaged"
        kind="warn"
        class="more"
      >
        {{ unmanaged }}
      </NoteBar>
      <label class="field">原因（选填）<el-input
        v-model="form.reason"
        placeholder="例如 离职"
        maxlength="32"
        :disabled="saving"
      /></label>
    </template>
    <template v-else-if="mode === 'move'">
      <label class="field">从<el-select
        v-model="form.from"
        aria-label="原部门"
        :disabled="saving"
      ><el-option
        v-for="o in fromOptions"
        :key="o.id"
        :label="o.label"
        :value="o.id"
      /></el-select></label>
      <div class="field">
        调到<DeptPicker
          v-model="form.to"
          :store="store"
          :exclude="form.from ? [form.from] : []"
          placeholder="选择新部门"
          :disabled="saving"
        />
      </div>
      <p class="help">
        将调整 {{ moving.length }} 人：{{ namesOf(moving) }}。职务和是否主部门不变，在其他部门的任职不受影响。
      </p>
      <NoteBar
        v-if="losing.length"
        kind="warn"
        class="more"
      >
        调走后，{{ namesOf(losing) }}不再是“{{ store.path(form.from!) }}”的部门管理员，需要时在新部门重新任命。{{ unmanaged }}
      </NoteBar>
    </template>
    <template v-else-if="mode === 'roles'">
      <el-checkbox
        v-model="form.sysadmin"
        :disabled="saving || users[0]?.id === auth.identity?.id"
      >
        系统管理员
      </el-checkbox>
      <p class="help indent">
        能管理全部人员、部门和系统设置，查看操作日志；看不到聊天内容。
      </p>
      <el-checkbox-group
        v-model="form.admins"
        :disabled="saving"
      >
        <el-checkbox
          v-for="d in users[0]?.depts"
          :key="d.dept_id"
          :value="d.dept_id"
        >
          部门管理员 · {{ store.path(d.dept_id) }}
        </el-checkbox>
      </el-checkbox-group>
      <p class="help indent">
        能维护这个部门及下级部门的人员、审核注册申请、向部门发公告。只能管本人直接所在的部门。
      </p>
      <NoteBar
        v-if="unmanaged"
        kind="warn"
        class="more"
      >
        {{ unmanaged }}
      </NoteBar>
    </template>
    <p
      v-if="passed.length && mode !== 'roles'"
      class="help"
    >
      跳过 {{ passed.length }} 人：{{ passed.join('、') }}。
    </p>
    <template #footer>
      <el-button
        :disabled="saving"
        @click="mode = undefined"
      >
        取消
      </el-button>
      <el-button
        :type="mode === 'disable' ? 'danger' : 'primary'"
        :loading="saving"
        :disabled="mode === 'move' && (!form.from || !form.to || !moving.length)"
        @click="submit"
      >
        {{ mode === 'disable' ? '禁用账号' : mode === 'move' ? '调整部门' : '保存' }}
      </el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.more { margin-top: 12px; }
.lead { margin: 0 0 12px; color: var(--ink); }
.field { margin-top: 16px; display: flex; flex-direction: column; gap: 6px; font-size: 13px; line-height: 20px; color: var(--ink2); }
.help { margin: 12px 0 0; font-size: 12px; line-height: 18px; color: var(--ink3); }
.help.indent { margin: 0 0 8px 22px; }
.el-checkbox-group { display: flex; flex-direction: column; }
</style>
