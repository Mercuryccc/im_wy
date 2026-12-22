<script setup lang="ts">
/** 选发布范围里的部门或人员。部门管理员只列自己管理的部门（含下级）和其中的人。 */
import { computed, ref } from 'vue'
import { primaryMembership } from '@im/core'
import type { DeptRef, OrgContact, OrgDept, UserRef } from '@im/protocol'
import ImDialog from '../components/ImDialog.vue'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import { avatarOf, book, bookTick } from '../im/session'
import { DEPTS_MAX, USERS_MAX } from './compose'
import { composeOptions } from './state'

const props = defineProps<{ kind: 'depts' | 'users'; depts: DeptRef[]; users: UserRef[] }>()
const emit = defineEmits<{ close: []; depts: [value: DeptRef[]]; users: [value: UserRef[]] }>()

const roots = computed<OrgDept[]>(() => {
  void bookTick.value
  if (composeOptions.value?.can_publish_all) return book.childrenOf(null)
  const mine = (composeOptions.value?.scope_depts ?? []).flatMap((d) => book.dept(d.id) ?? [])
  // 上级也在管理范围里的，跟着上级显示
  return mine.filter((d) => !book.deptPath(d.id).some((p) => p.id !== d.id && mine.some((m) => m.id === p.id)))
})
const allowed = computed(() => new Set(roots.value.flatMap((d) => book.deptAndDescendants(d.id))))

const depts = ref(new Map(props.depts.map((d) => [d.id, d])))
const users = ref(new Map(props.users.map((u) => [u.id, u])))
const expanded = ref(new Set(roots.value.map((d) => d.id)))
const current = ref(roots.value[0]?.id ?? 0)
const keyword = ref('')

const count = computed(() => (props.kind === 'depts' ? depts.value.size : users.value.size))
const max = computed(() => (props.kind === 'depts' ? DEPTS_MAX : USERS_MAX))

const tree = computed(() => {
  const out: Array<{ dept: OrgDept; level: number; leaf: boolean; covered: boolean }> = []
  const walk = (list: OrgDept[], level: number, covered: boolean) => {
    for (const dept of list) {
      const children = book.childrenOf(dept.id)
      out.push({ dept, level, leaf: !children.length, covered })
      if (expanded.value.has(dept.id)) walk(children, level + 1, covered || depts.value.has(dept.id))
    }
  }
  walk(roots.value, 0, false)
  return out
})

const people = computed<OrgContact[]>(() => {
  void bookTick.value
  const found = keyword.value.trim()
    ? book.search(keyword.value).filter((u) => u.depts?.some((d) => allowed.value.has(d.dept_id)) || composeOptions.value?.can_publish_all)
    : current.value ? book.membersOf(current.value) : []
  return found.filter((u) => !u.disabled && !u.limited)
})

function deptOf(u: OrgContact): string {
  const m = primaryMembership(u)
  return (m && book.dept(m.dept_id)?.name) ?? ''
}

function expand(id: number): void {
  if (!expanded.value.delete(id)) expanded.value.add(id)
}

function pickDept(dept: OrgDept): void {
  if (props.kind === 'users') {
    keyword.value = ''
    current.value = dept.id
    return
  }
  if (depts.value.delete(dept.id)) return
  if (count.value >= max.value) return
  // 已经包含在里面的下级部门不用再单独留着
  for (const id of book.deptAndDescendants(dept.id)) depts.value.delete(id)
  depts.value.set(dept.id, { id: dept.id, name: dept.name })
}

function pickUser(u: OrgContact): void {
  if (!users.value.delete(u.id) && count.value < max.value) users.value.set(u.id, { id: u.id, display_name: u.display_name })
}

function submit(): void {
  if (props.kind === 'depts') emit('depts', [...depts.value.values()])
  else emit('users', [...users.value.values()])
  emit('close')
}
</script>

<template>
  <ImDialog
    :title="kind === 'depts' ? '选择部门' : '选择人员'"
    :size="kind === 'depts' ? 'default' : 'lg'"
    :confirm-text="count ? `确定（${count}）` : '确定'"
    @cancel="emit('close')"
    @confirm="submit"
  >
    <label
      v-if="kind === 'users'"
      class="srch"
    ><ImIcon
      name="search"
      :size="16"
    /><input
      v-model="keyword"
      type="search"
      aria-label="搜索人员"
      placeholder="姓名、拼音或工号"
    ></label>
    <div class="cols">
      <div
        v-show="!keyword.trim()"
        class="bx1"
        :role="kind === 'depts' ? 'group' : 'navigation'"
        aria-label="部门"
      >
        <div
          v-for="n in tree"
          :key="n.dept.id"
          class="dr1"
          :style="{ paddingLeft: `${4 + n.level * 20}px` }"
        >
          <button
            v-if="!n.leaf"
            type="button"
            class="ib sm"
            :aria-label="`${expanded.has(n.dept.id) ? '收起' : '展开'}${n.dept.name}`"
            @click="expand(n.dept.id)"
          >
            <ImIcon
              :name="expanded.has(n.dept.id) ? 'chevron-down' : 'chevron-right'"
              :size="14"
            />
          </button>
          <span
            v-else
            class="sp"
          />
          <label
            v-if="kind === 'depts'"
            class="ck"
          ><input
            type="checkbox"
            :checked="n.covered || depts.has(n.dept.id)"
            :disabled="n.covered"
            @change="pickDept(n.dept)"
          ><i />{{ n.dept.name }}<small v-if="n.covered">已包含在上级部门里</small></label>
          <button
            v-else
            type="button"
            class="dn ell"
            :aria-current="current === n.dept.id || undefined"
            @click="pickDept(n.dept)"
          >
            {{ n.dept.name }}
          </button>
        </div>
      </div>
      <div
        v-if="kind === 'users'"
        class="bx1"
        role="group"
        aria-label="人员"
      >
        <label
          v-for="u in people"
          :key="u.id"
          class="ck pr1"
        ><input
          type="checkbox"
          :checked="users.has(u.id)"
          @change="pickUser(u)"
        ><i /><ImFace
          :name="u.display_name"
          :size="28"
          :user="{ id: u.id, avatar_ver: avatarOf(u.id) }"
          aria-hidden="true"
        /><span class="ell">{{ u.display_name }}</span><small class="ell">{{ deptOf(u) }}</small></label>
        <p
          v-if="!people.length"
          class="none"
        >
          {{ keyword.trim() ? '没有匹配的人' : '这里还没有可以选的人' }}
        </p>
      </div>
    </div>
    <span class="help">{{ count >= max ? `最多选 ${max} ${kind === 'depts' ? '个部门' : '人'}` : kind === 'depts' ? '选上级部门时包含全部下级部门' : '按通讯录可见性规则，你看不到的人员不会出现在这里' }}</span>
  </ImDialog>
</template>

<style scoped>
.cols {
  height: 360px;
  display: flex;
  gap: 12px;
}
.bx1 {
  flex: 1;
  min-width: 0;
  padding: 4px;
  overflow-y: auto;
  border: 1px solid var(--hl);
  border-radius: var(--r-ctl);
}
.dr1 {
  height: 36px;
  display: flex;
  align-items: center;
  gap: 4px;
}
.sp {
  flex: none;
  width: 28px;
}
.dn {
  flex: 1;
  height: 32px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--r-ctl-sm);
  background: none;
  text-align: left;
  color: var(--ink);
}
.dn:hover {
  background: var(--hv);
}
.dn[aria-current] {
  background: var(--bl-bg);
  color: var(--link);
}
.pr1 {
  width: 100%;
  height: 40px;
  padding: 0 8px;
  border-radius: var(--r-ctl-sm);
}
.pr1:hover {
  background: var(--hv);
}
.pr1 small {
  margin-left: auto;
}
small {
  font-size: 12px;
  color: var(--ink3);
}
.none {
  margin: 48px 0;
  text-align: center;
  font-size: 13px;
  color: var(--ink3);
}
</style>
