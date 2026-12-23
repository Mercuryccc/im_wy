<script setup lang="ts">
/**
 * 人员的账号操作，单人和批量共用：禁用、恢复、重置密码、解除锁定。
 * 先确认再执行；批量时做不了的人先挑出来说明，其余的逐个执行，没成功的列出原因。
 */
import type { AdminUser, AdminUserBatchResult } from '@im/protocol'
import { ElMessageBox } from 'element-plus'
import { computed, h, reactive, ref } from 'vue'
import { batchUsers, disableUser, enableUser, resetPassword, unlockUser } from '../../api/org'
import { NoteBar, confirmDanger, failResult, okResult } from '../../components/common'
import { labelOf, namesOf, type Blocked, type UserAction } from './limits'
import type { PasswordRow } from './PasswordDialog.vue'

const props = defineProps<{ blocked: Blocked }>()
/** changed：接口返回了人员对象时带上。 */
const emit = defineEmits<{ changed: [user?: AdminUser]; passwords: [title: string, rows: PasswordRow[]] }>()

const mode = ref<'disable'>()
const users = ref<AdminUser[]>([])
const skipped = ref<string[]>([])
const saving = ref(false)
const form = reactive({ reason: '' })
const names = computed(() => namesOf(users.value))

const idsOf = (list: AdminUser[]): number[] => list.map((u) => u.id)

async function run(work: () => Promise<void>): Promise<void> {
  saving.value = true
  try {
    await work()
    mode.value = undefined
  } catch (e) {
    failResult(e)
  } finally {
    saving.value = false
  }
}

/** 批量的结果：全部成功提示一句，有没成功的列出每个人的原因。 */
function report(done: string, list: AdminUser[], items: AdminUserBatchResult[]): void {
  const failed = items.filter((i) => !i.ok)
  if (!failed.length) return okResult(`${done} ${items.length} 人`)
  const lines = failed.map((i) => `${labelOf(list.find((u) => u.id === i.user_id)!)}：${i.err?.msg ?? '没有成功'}`)
  void ElMessageBox.alert(h('div', { class: 'confirm-box' }, lines.map((l) => h('p', l))), `${done} ${items.length - failed.length} 人，${failed.length} 人没有成功`, { confirmButtonText: '知道了' }).catch(() => undefined)
}

const disable = (): Promise<void> => run(async () => {
  const list = users.value
  const reason = form.reason.trim()
  if (list.length === 1) {
    const res = await disableUser(list[0]!.id, reason)
    emit('changed', res.user)
    if (res.incomplete) return unfinished(list)
    const groups = [res.transferred_groups && `转交了 ${res.transferred_groups} 个群`, res.untransferred_groups && `${res.untransferred_groups} 个群里没有别人能接手，没有转交`].filter(Boolean)
    return okResult([`已禁用${names.value}的账号`, ...groups].join('，'))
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

async function finish(list: AdminUser[]): Promise<void> {
  try {
    const { items } = await batchUsers({ action: 'disable', user_ids: idsOf(list) })
    emit('changed')
    const left = list.filter((u) => items.some((i) => i.user_id === u.id && i.incomplete))
    if (left.length) return unfinished(left)
    if (items.every((i) => i.err?.code === 'conflict')) return okResult('群和共享都已处理完，没有要补做的')
    report('已处理完', list, items)
  } catch (e) {
    failResult(e)
  }
}

async function enable(u: AdminUser): Promise<void> {
  const detail = '可以用原来的密码登录，重新加入所属部门的部门群。禁用时撤销的管理角色、转走的群主不恢复。'
  if (!(await confirmDanger(`恢复${labelOf(u)}的账号？`, { title: '恢复账号', detail, confirmText: '恢复账号' }))) return
  await run(async () => {
    emit('changed', await enableUser(u.id))
    okResult(`已恢复${u.display_name}的账号`)
  })
}

async function reset(list: AdminUser[]): Promise<void> {
  const detail = ['此人的全部终端立即下线，要用新密码重新登录。', skipped.value.length ? `跳过：${skipped.value.join('、')}。` : ''].join('')
  if (!(await confirmDanger(`重置${namesOf(list)}的密码？`, { title: '重置密码', detail: list.length > 1 ? detail.replace('此人', '这些人') : detail, confirmText: '重置密码' }))) return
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
  })
}

async function unlock(u: AdminUser): Promise<void> {
  await run(async () => {
    await unlockUser(u.id)
    okResult(`已解除${u.display_name}的锁定`)
    emit('changed')
  })
}

function start(action: UserAction, all: AdminUser[]): void {
  const list = all.filter((u) => !props.blocked(action, u))
  skipped.value = all.flatMap((u) => { const why = props.blocked(action, u); return why ? [`${u.display_name}（${why}）`] : [] })
  if (!list.length) return failResult(`不能对选中的人这样做：${skipped.value.join('、')}`)
  const first = list[0]!
  if (action === 'enable') return void enable(first)
  if (action === 'finish') return void finish(list)
  if (action === 'reset') return void reset(list)
  if (action === 'unlock') return void unlock(first)
  users.value = list
  form.reason = ''
  mode.value = 'disable'
}

defineExpose({ start })
</script>

<template>
  <el-dialog
    :model-value="!!mode"
    title="禁用账号"
    width="480px"
    align-center
    append-to-body
    destroy-on-close
    :close-on-click-modal="false"
    @update:model-value="mode = undefined"
  >
    <template v-if="mode === 'disable'">
      <p class="lead">
        禁用{{ users.length === 1 ? labelOf(users[0]!) : names }}的账号？
      </p>
      <NoteBar kind="warn">
        禁用后不能登录，已登录的终端立即下线。历史消息保留，其建立的群自动转交给群内其他管理员；管理角色同时撤销，恢复账号时不会恢复。
      </NoteBar>
      <label class="field">原因（选填）<el-input
        v-model="form.reason"
        placeholder="例如 离职"
        maxlength="32"
      /></label>
    </template>
    <p
      v-if="skipped.length"
      class="help"
    >
      跳过 {{ skipped.length }} 人：{{ skipped.join('、') }}。
    </p>
    <template #footer>
      <el-button @click="mode = undefined">
        取消
      </el-button>
      <el-button
        type="danger"
        :loading="saving"
        @click="disable"
      >
        禁用账号
      </el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.lead { margin: 0 0 12px; color: var(--ink); }
.field { margin-top: 16px; display: flex; flex-direction: column; gap: 6px; font-size: 13px; line-height: 20px; color: var(--ink2); }
.help { margin: 12px 0 0; font-size: 12px; line-height: 18px; color: var(--ink3); }
</style>
