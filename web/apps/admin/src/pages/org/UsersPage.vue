<script setup lang="ts">
/**
 * 人员与部门（原型 AdminUsers；接口 docs/api/http/admin.md「人员」「部门」）。
 * 系统管理员看全部；部门管理员只看到管理范围（所管部门及下级部门），由服务端按角色过滤。
 */
import type { AdminUser, AdminUserCreateResponse, AdminUserExportRequest } from '@im/protocol'
import { computed, onMounted, ref, watch } from 'vue'
import { useAuthStore } from '../../auth'
import { downloadTemplate } from '../../api/import'
import { exportUsers } from '../../api/org'
import MenuIcon from '../../components/MenuIcon.vue'
import { AdminPage, NoteBar, PageTabs, failResult, okResult } from '../../components/common'
import DeptActions from './DeptActions.vue'
import DeptTree from './DeptTree.vue'
import ImportDialog from './ImportDialog.vue'
import PasswordDialog from './PasswordDialog.vue'
import RegPanel from './RegPanel.vue'
import { guardPasswords } from './leave'
import { useLimits } from './limits'
import UserActions from './UserActions.vue'
import UserDrawer from './UserDrawer.vue'
import UserList from './UserList.vue'
import { useDepts } from './useDepts'

const auth = useAuthStore()
const depts = useDepts()
/** 选中的部门；0 表示部门树还没取到。 */
const deptId = ref(0)
const deptActions = ref<InstanceType<typeof DeptActions>>()
const list = ref<InstanceType<typeof UserList>>()
const drawer = ref<InstanceType<typeof UserDrawer>>()
const passwords = ref<InstanceType<typeof PasswordDialog>>()
const actions = ref<InstanceType<typeof UserActions>>()
const blocked = useLimits(depts)
const exporting = ref(false)
const importer = ref<InstanceType<typeof ImportDialog>>()
const regs = ref<InstanceType<typeof RegPanel>>()
const tab = ref<'users' | 'regs'>('users')
const tabs = computed(() => [
  // 管多个部门时，同一个人可能在几个部门里，加起来不准，就不显示
  { key: 'users' as const, label: '人员', count: depts.tops.value.length === 1 ? depts.tops.value[0]!.total_count : undefined },
  { key: 'regs' as const, label: '注册审核', count: regs.value?.pendingCount, todo: true },
])

guardPasswords(() => !!(actions.value?.resetting || drawer.value?.creating || passwords.value?.visible || importer.value?.unsaved))

/** 第一次取到部门树、或选中的部门没有了：选管理范围最上面的部门。 */
watch(depts.tops, (tops) => {
  if (!depts.byId.value.get(deptId.value)?.managed) deptId.value = tops[0]?.id ?? 0
})

async function loadDepts(): Promise<void> {
  await depts.load()
  if (depts.error.value) failResult(depts.error.value)
}
onMounted(loadDepts)

/** 人员变了：列表和部门人数都重新取。 */
async function reload(): Promise<void> {
  await Promise.all([list.value?.load(), loadDepts()])
}

/** 做了账号操作：抽屉开着时里面的账号信息也换成最新的。 */
async function onActed(user?: AdminUser): Promise<void> {
  await reload()
  drawer.value?.refresh(user ? [user] : (list.value?.rows ?? []))
}

/** 导出选中的人，没有选就按列表当前的筛选条件。 */
async function doExport(users: AdminUser[] = []): Promise<void> {
  const req: AdminUserExportRequest = users.length ? { user_ids: users.map((u) => u.id) } : { ...list.value?.filters }
  exporting.value = true
  try {
    okResult(`已导出${await exportUsers(req)}`)
  } catch (e) {
    failResult(e)
  } finally {
    exporting.value = false
  }
}

/** 部门变了：名称和路径也显示在列表里，一起重新取；新建的选中它，删掉的选中上级。 */
async function onDeptChanged(selectId: number): Promise<void> {
  await loadDepts()
  // 要选的部门已经被别人删掉时，选管理范围最上面的
  const next = depts.byId.value.has(selectId) ? selectId : (depts.tops.value[0]?.id ?? 0)
  const same = next === deptId.value
  deptId.value = next
  if (same) await list.value?.load()
}

function onCreated(res: AdminUserCreateResponse): void {
  const { id, display_name: name, username } = res.user
  passwords.value?.show(`已新建人员${name}`, [{ id, name, username, password: res.initial_password }])
  void reload()
}
</script>

<template>
  <AdminPage
    title="人员与部门"
    :desc="auth.isSysadmin ? '维护部门树和账号，审核自助注册申请。一人可属于多个部门。' : '维护所管部门及其下级部门的人员，审核这些部门的注册申请。'"
  >
    <template #actions>
      <el-button
        :disabled="!deptId"
        :loading="exporting"
        @click="doExport()"
      >
        <MenuIcon
          name="download"
          :size="16"
        />导出
      </el-button>
      <el-button
        v-if="auth.isSysadmin"
        @click="importer?.show()"
      >
        <MenuIcon
          name="upload"
          :size="16"
        />Excel 批量导入
      </el-button>
      <el-button
        type="primary"
        :disabled="!deptId"
        @click="drawer?.show(undefined, deptId)"
      >
        <MenuIcon
          name="plus"
          :size="16"
        />新建人员
      </el-button>
    </template>
    <NoteBar>
      组织由本系统维护：{{ auth.isSysadmin ? '人员和部门在这里新建和编辑，也可以用 Excel 模板批量导入' : '人员在这里新建和编辑，部门由系统管理员维护' }}；自助注册的账号审核通过后加入。
      <template
        v-if="auth.isSysadmin"
        #extra
      >
        <el-button
          link
          type="primary"
          @click="downloadTemplate().catch(failResult)"
        >
          下载导入模板
        </el-button>
      </template>
    </NoteBar>
    <PageTabs
      v-model="tab"
      :tabs="tabs"
      label="人员与审核"
    />
    <div
      v-show="tab === 'users'"
      class="cols"
    >
      <DeptTree
        v-model="deptId"
        :store="depts"
      >
        <template
          v-if="auth.isSysadmin && deptId"
          #actions
        >
          <DeptActions
            ref="deptActions"
            :store="depts"
            :dept-id="deptId"
            @changed="onDeptChanged"
          />
        </template>
        <template
          v-if="auth.isSysadmin"
          #admins
        >
          <el-button
            link
            type="primary"
            @click="deptActions?.showAdmins()"
          >
            {{ depts.byId.value.get(deptId)?.admins.length ? '更换' : '设置' }}
          </el-button>
        </template>
      </DeptTree>
      <UserList
        v-if="deptId"
        ref="list"
        class="list"
        :store="depts"
        :dept-id="deptId"
        :blocked="blocked"
        @edit="(u) => drawer?.show(u)"
        @action="(action, users) => actions?.start(action, users)"
        @export="doExport"
        @dept-gone="loadDepts"
      />
    </div>
    <RegPanel
      v-show="tab === 'regs'"
      ref="regs"
      :store="depts"
      @approved="reload"
    />
    <UserDrawer
      ref="drawer"
      :store="depts"
      @saved="reload"
      @created="onCreated"
    >
      <template #account="{ user }">
        <div class="account">
          <div>
            <b>账号状态</b>
            <span v-if="user.builtin">内置管理员账号不受禁用规则影响。</span>
            <span v-else>{{ user.state === 'disabled' ? '禁用后不能登录，历史消息保留。' : '启用后可以登录桌面端、手机 App 和网页。' }}</span>
          </div>
          <template v-if="user.builtin">
            始终启用
          </template>
          <template v-else>
            {{ user.state === 'disabled' ? '已禁用' : '启用' }}
            <el-switch
              :model-value="user.state !== 'disabled'"
              :disabled="!!blocked(user.state === 'disabled' ? 'enable' : 'disable', user)"
              aria-label="启用账号"
              @change="actions?.start(user.state === 'disabled' ? 'enable' : 'disable', [user])"
            />
          </template>
        </div>
      </template>
      <template #footer="{ user }">
        <el-button
          v-if="!blocked('reset', user)"
          @click="actions?.start('reset', [user])"
        >
          <MenuIcon
            name="key"
            :size="16"
          />重置密码
        </el-button>
      </template>
    </UserDrawer>
    <UserActions
      ref="actions"
      :store="depts"
      :dept-id="deptId"
      :blocked="blocked"
      @changed="onActed"
      @passwords="(title, rows) => passwords?.show(title, rows)"
    />
    <PasswordDialog ref="passwords" />
    <ImportDialog
      ref="importer"
      @imported="reload"
    />
  </AdminPage>
</template>

<style scoped>
.cols { display: flex; gap: 24px; align-items: stretch; }
.list { flex: 1; }
.account { display: flex; align-items: center; gap: 8px; font-size: 13px; line-height: 20px; color: var(--ink2); }
.account > div:first-child { flex: 1; display: flex; flex-direction: column; }
.account b { font-weight: 500; color: var(--ink); }
.account div > span { font-size: 12px; line-height: 18px; color: var(--ink3); }
</style>
