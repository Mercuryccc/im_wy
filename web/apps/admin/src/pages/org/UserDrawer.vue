<script setup lang="ts">
/**
 * 新建、编辑人员的抽屉（原型 AdminUsers）。
 * 部门管理员：不能改工号；管理范围外的部门条目原样保留；主部门不在范围内的人只能改本部门的职务；不能改系统管理员。
 * 禁用、重置密码不和“保存”混在一起：由页面单独确认后立即执行，抽屉里的信息随后更新。
 */
import type { AdminUser, AdminUserCreateResponse } from '@im/protocol'
import { computed, reactive, ref } from 'vue'
import { useAuthStore } from '../../auth'
import { createUser, updateUser } from '../../api/org'
import MenuIcon from '../../components/MenuIcon.vue'
import { AdminForm, NoteBar, StatusTag, failResult, okResult } from '../../components/common'
import { fullTime, shortTime } from '../../format'
import DeptPicker from './DeptPicker.vue'
import { USER_SOURCES, userState } from './labels'
import PersonCell from './PersonCell.vue'
import { changes, createBody, mainDept, saveErrors, toForm, userRules } from './userForm'
import type { DeptStore } from './useDepts'

const props = defineProps<{ store: DeptStore }>()
const emit = defineEmits<{ saved: [user: AdminUser]; created: [res: AdminUserCreateResponse] }>()

const auth = useAuthStore()
const visible = ref(false)
const user = ref<AdminUser>()
const form = reactive(toForm())
const errors = ref<Record<string, string>>({})
const saving = ref(false)
const picking = ref(false)
const formRef = ref<{ submit: () => Promise<void> }>()

const builtin = computed(() => user.value?.builtin ?? false)
const rules = computed(() => userRules(form, builtin.value))
const managed = (deptId: number): boolean => props.store.byId.value.get(deptId)?.managed ?? false
/** 部门管理员碰不了系统管理员的账号。 */
const locked = computed(() => !auth.isSysadmin && (user.value?.roles.some((r) => r.role === 'sysadmin') ?? false))
/** 能改姓名、手机号、所属部门：主部门在管理范围内。 */
const canProfile = computed(() => !locked.value && (auth.isSysadmin || !user.value || managed(user.value.depts.find((d) => d.primary)?.dept_id ?? 0)))
const canDepts = computed(() => canProfile.value && !builtin.value)
const canTitle = (deptId: number): boolean => !locked.value && !builtin.value && managed(deptId)
const main = computed(() => mainDept(form))
const others = computed(() => form.depts.filter((d) => !d.primary))
const roleText = computed(() => {
  const list = user.value?.roles ?? []
  if (!list.length) return '普通成员'
  return list.map((r) => (r.role === 'sysadmin' ? `系统管理员${builtin.value ? '（内置）' : ''}` : `部门管理员 · ${r.dept ? props.store.path(r.dept.id) : ''}`)).join('、')
})

function show(u: AdminUser | undefined, deptId?: number): void {
  user.value = u
  Object.assign(form, toForm(u, deptId))
  errors.value = {}
  picking.value = false
  visible.value = true
}

function setPrimary(deptId: number): void {
  for (const d of form.depts) d.primary = d.dept_id === deptId
}
function addDept(deptId: number | undefined): void {
  picking.value = false
  if (deptId) form.depts.push({ dept_id: deptId, title: '', primary: form.depts.length === 0, sort: 0 })
}
function removeDept(deptId: number): void {
  form.depts = form.depts.filter((d) => d.dept_id !== deptId)
  // 去掉的是主部门：剩下的里面第一个能管的接上
  if (!mainDept(form)) {
    const next = form.depts.find((d) => managed(d.dept_id))
    if (next) next.primary = true
  }
}

async function save(): Promise<void> {
  const old = user.value
  const patch = old ? changes(old, form) : undefined
  if (old && !patch) {
    visible.value = false
    return
  }
  saving.value = true
  errors.value = {}
  try {
    if (old && patch) {
      const saved = await updateUser(old.id, patch)
      okResult(`已保存${saved.display_name}的修改`)
      emit('saved', saved)
    } else {
      emit('created', await createUser(createBody(form)))
    }
    visible.value = false
  } catch (e) {
    errors.value = saveErrors(e)
    if (!Object.values(errors.value).some(Boolean)) failResult(e)
  } finally {
    saving.value = false
  }
}

/** 页面在抽屉外面做了禁用、重置、改角色：换成最新的账号信息，没保存的修改留着。 */
function refresh(list: AdminUser[]): void {
  const latest = list.find((u) => u.id === user.value?.id)
  if (visible.value && latest) user.value = latest
}

defineExpose({ show, refresh })
</script>

<template>
  <el-drawer
    v-model="visible"
    :title="user ? '编辑人员' : '新建人员'"
    :close-on-click-modal="false"
    destroy-on-close
  >
    <div
      v-if="user"
      class="who"
    >
      <PersonCell
        :name="user.display_name"
        :builtin="builtin"
        :size="44"
        :sub="`登录账号 ${user.username} · ${USER_SOURCES[user.source] ?? user.source}`"
      />
      <StatusTag v-bind="userState(user)" />
    </div>
    <NoteBar v-if="builtin">
      系统内置管理员账号：不能禁用或删除，工号和部门不能修改。
    </NoteBar>
    <NoteBar v-else-if="locked">
      系统管理员的账号只能由系统管理员修改。
    </NoteBar>
    <NoteBar v-else-if="!canProfile">
      此人的主部门不在你的管理范围内，只能修改在你所管部门的职务。
    </NoteBar>

    <AdminForm
      ref="formRef"
      :model="form"
      :rules="rules"
      :errors="errors"
      :actions="false"
      label-position="top"
      @submit="save"
    >
      <div class="two">
        <el-form-item
          label="姓名"
          prop="display_name"
        >
          <el-input
            v-model="form.display_name"
            placeholder="请输入姓名"
            maxlength="32"
            :disabled="!canProfile"
          />
        </el-form-item>
        <el-form-item
          label="工号"
          prop="employee_no"
        >
          <el-input
            v-model="form.employee_no"
            :placeholder="builtin ? '—' : '例如 IT0046'"
            maxlength="32"
            :disabled="builtin || (!!user && !auth.isSysadmin)"
          />
        </el-form-item>
        <el-form-item
          label="手机号"
          prop="phone"
        >
          <el-input
            v-model="form.phone"
            placeholder="11 位手机号"
            maxlength="11"
            :disabled="!canProfile"
          />
        </el-form-item>
        <el-form-item
          label="邮箱"
          prop="email"
        >
          <el-input
            v-model="form.email"
            placeholder="可不填"
            maxlength="128"
            :disabled="!canProfile"
          />
        </el-form-item>
        <el-form-item
          label="职务"
          prop="title"
          :class="{ 'is-required': !builtin }"
        >
          <el-input
            v-if="main"
            v-model="main.title"
            placeholder="例如 运维工程师"
            maxlength="32"
            :disabled="!canTitle(main.dept_id)"
          />
          <el-input
            v-else
            placeholder="先选所属部门"
            disabled
          />
        </el-form-item>
        <el-form-item
          label="入职日期"
          prop="joined_on"
        >
          <el-date-picker
            v-model="form.joined_on"
            value-format="YYYY-MM-DD"
            placeholder="选择日期"
            style="width: 100%"
            :disabled="!canProfile"
          />
        </el-form-item>
      </div>
      <el-form-item
        label="所属部门"
        prop="depts"
        :class="{ 'is-required': !builtin }"
      >
        <div class="chips">
          <span
            v-for="d in form.depts"
            :key="d.dept_id"
            class="chip"
          >
            {{ store.path(d.dept_id) }}
            <span
              v-if="d.primary"
              class="tag"
            >主部门</span>
            <button
              v-else-if="canDepts && managed(d.dept_id)"
              type="button"
              class="set-main"
              @click="setPrimary(d.dept_id)"
            >设为主部门</button>
            <button
              v-if="canDepts && managed(d.dept_id)"
              type="button"
              class="remove"
              :aria-label="`移除 ${store.path(d.dept_id)}`"
              @click="removeDept(d.dept_id)"
            ><MenuIcon
              name="close"
              :size="14"
            /></button>
          </span>
          <el-button
            v-if="canDepts && !picking"
            size="small"
            @click="picking = true"
          >
            <MenuIcon
              name="plus"
              :size="14"
            />添加部门
          </el-button>
        </div>
        <DeptPicker
          v-if="picking"
          class="picker"
          :store="store"
          :model-value="undefined"
          :exclude="form.depts.map((d) => d.dept_id)"
          @update:model-value="addDept"
        />
        <span class="help">一人可属于多个部门；主部门决定通讯录里的默认位置。</span>
      </el-form-item>
      <el-form-item
        v-for="d in others"
        :key="d.dept_id"
        :label="`在「${store.path(d.dept_id)}」的职务`"
      >
        <el-input
          v-model="d.title"
          placeholder="可不填"
          maxlength="32"
          :disabled="!canTitle(d.dept_id)"
        />
      </el-form-item>
    </AdminForm>

    <template v-if="user">
      <hr>
      <slot
        name="account"
        :user="user"
      />
      <dl>
        <dt>角色</dt><dd>{{ roleText }}</dd>
        <dt>最近登录</dt><dd>{{ user.last_login_at ? shortTime(user.last_login_at) : '还没有登录过' }}</dd>
        <dt>创建</dt><dd>{{ builtin ? '系统安装时创建' : fullTime(user.created_at) }}</dd>
      </dl>
    </template>
    <p
      v-else
      class="help"
    >
      创建后显示一次初始密码，请当面或经内部渠道交给本人。
    </p>

    <template #footer>
      <slot
        v-if="user"
        name="footer"
        :user="user"
      />
      <span style="flex: 1" />
      <el-button @click="visible = false">
        取消
      </el-button>
      <el-button
        type="primary"
        :loading="saving"
        :disabled="locked"
        @click="formRef?.submit()"
      >
        {{ user ? '保存' : '创建' }}
      </el-button>
    </template>
  </el-drawer>
</template>

<style scoped>
.who { margin-bottom: 20px; padding: 12px 16px; border-radius: var(--r-card); background: var(--th); box-shadow: inset 0 0 0 1px var(--hl); display: flex; align-items: center; justify-content: space-between; gap: 12px; font-size: 15px; }
.note-bar { margin-bottom: 20px; }
.two { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); column-gap: 16px; }
.chips { width: 100%; display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.chip { height: 32px; padding: 0 4px 0 12px; border: 1px solid var(--btn-ln); border-radius: var(--r-ctl); background: var(--btn); display: inline-flex; align-items: center; gap: 8px; font-size: 13px; line-height: 20px; white-space: nowrap; color: var(--ink); }
.tag { height: 18px; padding: 0 6px; border-radius: var(--r-sm); background: var(--tg); color: var(--tg-tx); font-size: 11px; line-height: 18px; font-weight: 500; }
.chip button { border: 0; border-radius: var(--r-sm); background: none; font: inherit; cursor: pointer; }
.chip button:hover { background: var(--hv); }
.set-main { height: 24px; padding: 0 6px; font-size: 12px; color: var(--link); }
.remove { width: 24px; height: 24px; padding: 0; display: inline-flex; align-items: center; justify-content: center; color: var(--ink3); }
.picker { margin-top: 8px; }
.help { margin: 4px 0 0; font-size: 12px; line-height: 18px; color: var(--ink3); }
hr { height: 1px; margin: 4px 0 20px; border: 0; background: var(--hl); }
dl { margin: 20px 0 0; display: grid; grid-template-columns: auto minmax(0, 1fr); gap: 4px 16px; font-size: 13px; line-height: 20px; }
dt { color: var(--ink3); }
dd { margin: 0; color: var(--ink); }
</style>
