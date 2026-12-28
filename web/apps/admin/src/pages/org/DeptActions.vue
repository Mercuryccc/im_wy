<script setup lang="ts">
/** 部门维护（只有系统管理员）：新建、编辑、移动、排序、删除部门，更换部门管理员。都针对左边选中的部门。 */
import { ApiError } from '@im/core'
import type { AdminDeptNotEmptyDetails } from '@im/protocol'
import { computed, reactive, ref } from 'vue'
import { fieldErrors } from '../../api/http'
import { changedByOthers, merge } from '../../api/merge'
import { createDept, deleteDept, setDeptAdmins, sortDepts, updateDept } from '../../api/org'
import MenuIcon from '../../components/MenuIcon.vue'
import { AdminForm, NoteBar, confirmDanger, failResult, okResult } from '../../components/common'
import DeptPicker from './DeptPicker.vue'
import { noAdminNote } from './limits'
import MemberPicker from './MemberPicker.vue'
import type { DeptNode, DeptStore } from './useDepts'

const GONE = '这个部门已被删除，已重新取部门'

const props = defineProps<{ store: DeptStore; deptId: number }>()
/** selectId：接下来该选中的部门。 */
const emit = defineEmits<{ changed: [selectId: number] }>()

const dept = computed(() => props.store.byId.value.get(props.deptId))
const siblings = computed(() => (dept.value?.parent_id ? (props.store.byId.value.get(dept.value.parent_id)?.children ?? []) : []))
const index = computed(() => siblings.value.findIndex((d) => d.id === props.deptId))

const formRef = ref<{ submit: () => Promise<void> }>()
const mode = ref<'new' | 'edit' | 'admins'>()
const form = reactive({ name: '', code: '', parent_id: undefined as number | undefined, leader_ids: [] as number[], admin_ids: [] as number[] })
const errors = ref<Record<string, string>>({})
const saving = ref(false)
/** 弹窗针对的部门：打开时定下来，之后左边选中的部门变了也不跟着换；内容是最近一次核对时的，用来比出自己改了什么。 */
const target = ref<DeptNode>()
const title = computed(() => ({ new: `在「${target.value?.name}」下新建部门`, edit: '编辑部门', admins: `「${target.value?.name}」的部门管理员` })[mode.value ?? 'new'])

/** 不能移到自己和自己的下级下面。 */
const selfAndBelow = computed(() => {
  const ids: number[] = []
  const walk = (n?: DeptNode): void => {
    if (!n) return
    ids.push(n.id)
    n.children.forEach(walk)
  }
  walk(target.value)
  return ids
})

function show(next: 'new' | 'edit' | 'admins'): void {
  const d = dept.value
  if (!d) return
  Object.assign(form, contentOf(d), next === 'new' ? { name: '', code: '' } : {})
  target.value = d
  errors.value = {}
  mode.value = next
}

const LABELS = { name: '名称', code: '编号', parent_id: '上级部门', leader_ids: '领导', admin_ids: '管理员' }
type Content = typeof form
const contentOf = (d: DeptNode): Content => ({ name: d.name, code: d.code ?? '', parent_id: d.parent_id ?? undefined, leader_ids: d.leaders.map((u) => u.id), admin_ids: d.admins.map((u) => u.id) })
/** 管理员没有先后，排好再比：不然同样几个人会被当成改过。领导有先后，不能排。 */
const byId = (c: Content): Content => ({ ...c, admin_ids: [...c.admin_ids].sort((a, b) => a - b) })

/**
 * 保存前重新取一次部门树，和最新的合并（见 api/merge.ts）：没改过的换成最新的，比较的基准也跟着换。
 * 返回要提交的内容；部门没有了、两边改了同一项时不提交，返回 undefined。
 */
async function pending(d: DeptNode): Promise<Partial<Content> | undefined> {
  await props.store.load()
  if (props.store.error.value) throw props.store.error.value
  const now = props.store.byId.value.get(d.id)
  if (!now) throw new ApiError(404, 'not_found', '')
  const mine = { ...form, name: form.name.trim(), code: form.code.trim(), parent_id: form.parent_id ?? d.parent_id ?? undefined }
  const merged = merge(byId(contentOf(d)), byId(mine), byId(contentOf(now)))
  target.value = now
  Object.assign(form, merged.next)
  if (!merged.clash.length) return merged.patch ?? {}
  failResult(changedByOthers('这个部门', merged, (k) => LABELS[k]))
  return undefined
}

/** 部门没有了、同级部门变了：说明原因并重新取部门；不是这类错误返回 false。 */
function stale(e: unknown, parentGone = false): boolean {
  if (!(e instanceof ApiError)) return false
  const moved = (e.details.fields as Record<string, string> | undefined)?.dept_ids === 'mismatch'
  if (e.code !== 'not_found' && !moved) return false
  failResult(moved ? '同级部门有变化，已刷新，请再试一次' : parentGone ? '这个部门或选的上级部门已被删除，已重新取部门' : GONE)
  mode.value = undefined
  emit('changed', props.deptId)
  return true
}

async function save(): Promise<void> {
  const d = target.value
  if (!d || !mode.value) return
  saving.value = true
  errors.value = {}
  try {
    let selectId = d.id
    if (mode.value === 'new') {
      const created = await createDept({ parent_id: d.id, name: form.name.trim(), code: form.code.trim() || undefined })
      selectId = created.id
      okResult(`已新建部门${created.name}`)
    } else {
      const patch = await pending(d)
      if (!patch) return
      if (patch.admin_ids) {
        await setDeptAdmins(d.id, patch.admin_ids)
        okResult(patch.admin_ids.length ? '已更换部门管理员' : '已取消部门管理员')
      } else if (Object.keys(patch).length) {
        await updateDept(d.id, patch)
        okResult('已保存部门的修改')
      }
    }
    mode.value = undefined
    emit('changed', selectId)
  } catch (e) {
    if (stale(e, mode.value === 'edit' && props.store.byId.value.has(d.id))) return
    const repeated = e instanceof ApiError && e.code === 'conflict' ? { name: '同一上级下已有这个名称的部门', code: '这个编号已被其他部门使用' }[String(e.details.field)] : undefined
    errors.value = repeated ? { [String((e as ApiError).details.field)]: repeated } : fieldErrors(e, { 'user_ids.not_direct_member': '只能选本部门的直属人员' })
    if (!Object.keys(errors.value).length || errors.value.user_ids) failResult(errors.value.user_ids ?? e)
  } finally {
    saving.value = false
  }
}

async function move(step: -1 | 1): Promise<void> {
  const parentId = dept.value?.parent_id
  const ids = siblings.value.map((d) => d.id)
  const [from, to] = [index.value, index.value + step]
  if (!parentId || from < 0 || to < 0 || to >= ids.length) return
  ;[ids[from], ids[to]] = [ids[to]!, ids[from]!]
  try {
    await sortDepts(parentId, ids)
    emit('changed', props.deptId)
  } catch (e) {
    if (!stale(e)) failResult(e)
  }
}

/** 哪些东西挡住了删除。 */
function blockers(d: AdminDeptNotEmptyDetails): string {
  const parts = [
    d.members && `${d.members} 名人员（含已禁用的）`,
    d.children && `${d.children} 个下级部门`,
    d.pending_registrations && `${d.pending_registrations} 条待审核的注册申请`,
    d.visibility_rules && `${d.visibility_rules} 条可见性规则在引用`,
    d.space_entries && `部门空间里 ${d.space_entries} 个文件或文件夹（含回收站）`,
  ]
  return `还不能删除，要先处理：${parts.filter(Boolean).join('、')}`
}

async function remove(): Promise<void> {
  const d = dept.value
  if (!d?.parent_id) return
  const detail = '只能删除没有人员、没有下级部门的空部门。部门群随之解散，部门空间一并删除，不能恢复。'
  if (!(await confirmDanger(`删除部门「${d.name}」？`, { title: '删除部门', detail, confirmText: '删除' }))) return
  try {
    await deleteDept(d.id)
    okResult(`已删除部门${d.name}`)
    emit('changed', d.parent_id)
  } catch (e) {
    if (stale(e)) return
    failResult(e instanceof ApiError && e.code === 'dept_not_empty' ? blockers(e.details as AdminDeptNotEmptyDetails) : e)
  }
}

function onCommand(cmd: string): void {
  if (cmd === 'edit') show('edit')
  else if (cmd === 'remove') void remove()
  else void move(cmd === 'up' ? -1 : 1)
}

defineExpose({ showAdmins: () => show('admins') })
</script>

<template>
  <span class="dept-actions">
    <button
      type="button"
      class="icon"
      :title="`在「${dept?.name}」下新建部门`"
      aria-label="新建部门"
      @click="show('new')"
    >
      <MenuIcon
        name="plus"
        :size="16"
      />
    </button>
    <el-dropdown
      trigger="click"
      @command="onCommand"
    >
      <button
        type="button"
        class="icon"
        aria-label="部门操作"
      >
        <MenuIcon
          name="more"
          :size="16"
        />
      </button>
      <template #dropdown>
        <el-dropdown-menu>
          <el-dropdown-item command="edit">
            <MenuIcon
              name="edit"
              :size="16"
            />编辑部门
          </el-dropdown-item>
          <el-dropdown-item
            command="up"
            :disabled="index <= 0"
          >
            <MenuIcon
              name="up"
              :size="16"
            />上移
          </el-dropdown-item>
          <el-dropdown-item
            command="down"
            :disabled="index < 0 || index === siblings.length - 1"
          >
            <MenuIcon
              name="down"
              :size="16"
            />下移
          </el-dropdown-item>
          <el-dropdown-item
            command="remove"
            class="is-danger"
            :disabled="!dept?.parent_id"
          >
            <MenuIcon
              name="trash"
              :size="16"
            />删除部门
          </el-dropdown-item>
        </el-dropdown-menu>
      </template>
    </el-dropdown>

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
      <AdminForm
        ref="formRef"
        :inert="saving || undefined"
        :model="form"
        :rules="{ name: [{ required: true, whitespace: true, message: '请填写部门名称', trigger: 'blur' }] }"
        :errors="errors"
        :actions="false"
        label-position="top"
        @submit="save"
      >
        <template v-if="mode === 'admins'">
          <MemberPicker
            v-model="form.admin_ids"
            :dept-id="target?.id ?? 0"
            :picked="target?.admins ?? []"
          />
          <p class="help">
            只能选本部门的直属人员，不选表示不设。部门管理员能维护本部门及下级部门的人员、审核注册申请，也是本部门群的群管理员。
          </p>
          <NoteBar
            v-if="target?.admins.length && !form.admin_ids.length"
            kind="warn"
            class="more"
          >
            {{ noAdminNote('本部门') }}
          </NoteBar>
        </template>
        <template v-else>
          <el-form-item
            label="部门名称"
            prop="name"
          >
            <el-input
              v-model="form.name"
              placeholder="例如 运维组"
              maxlength="32"
            />
          </el-form-item>
          <el-form-item
            label="部门编号"
            prop="code"
          >
            <el-input
              v-model="form.code"
              placeholder="可不填，例如 D-0102"
              maxlength="32"
            />
          </el-form-item>
          <template v-if="mode === 'edit'">
            <el-form-item
              v-if="target?.parent_id"
              label="上级部门"
              prop="parent_id"
            >
              <DeptPicker
                v-model="form.parent_id"
                :store="store"
                :exclude="selfAndBelow"
                placeholder="上级部门"
              />
            </el-form-item>
            <el-form-item
              label="部门领导"
              prop="leader_ids"
            >
              <MemberPicker
                v-model="form.leader_ids"
                :dept-id="target?.id ?? 0"
                :picked="target?.leaders ?? []"
              />
              <p class="help">
                第一个是部门负责人；只能选本部门的直属人员。
              </p>
            </el-form-item>
          </template>
        </template>
      </AdminForm>
      <template #footer>
        <el-button
          :disabled="saving"
          @click="mode = undefined"
        >
          取消
        </el-button>
        <el-button
          type="primary"
          :loading="saving"
          @click="formRef?.submit()"
        >
          {{ mode === 'new' ? '创建' : '保存' }}
        </el-button>
      </template>
    </el-dialog>
  </span>
</template>

<style scoped>
.dept-actions { display: flex; align-items: center; }
.icon { width: 28px; height: 28px; padding: 0; border: 0; border-radius: var(--r-ctl-sm); background: none; color: var(--ink2); display: inline-flex; align-items: center; justify-content: center; cursor: pointer; }
.icon:hover { background: var(--hv); }
.more { margin-top: 12px; }
.help { margin: 6px 0 0; font-size: 12px; line-height: 18px; color: var(--ink3); }
</style>
