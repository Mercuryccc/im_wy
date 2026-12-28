<script setup lang="ts">
/** 部门卡片（原型 AdminUsers 左栏）：搜索、部门树带人数、底部是所选部门的管理员。 */
import { ImAvatar } from '@im/ui'
import { computed, ref, watch } from 'vue'
import MenuIcon from '../../components/MenuIcon.vue'
import { postOf } from './rules'
import type { DeptNode, DeptStore } from './useDepts'

const props = defineProps<{ store: DeptStore }>()
const current = defineModel<number>({ required: true })

const keyword = ref('')
const open = ref(new Set<number>())
const selected = computed(() => props.store.byId.value.get(current.value))

/** 所选部门的上级都展开，选中的那一行才看得见。 */
watch(
  selected,
  (node) => {
    if (!node) return
    const next = new Set(open.value)
    next.add(node.id)
    for (let id = node.parent_id; id; id = props.store.byId.value.get(id)?.parent_id) next.add(id)
    open.value = next
  },
  { immediate: true },
)

/** 管理范围最上面的几个部门一开始都看得见：上级是灰的，用键盘展不开。 */
watch(
  props.store.tops,
  (tops) => {
    const next = new Set(open.value)
    for (const t of tops) for (let id = t.parent_id; id; id = props.store.byId.value.get(id)?.parent_id) next.add(id)
    open.value = next
  },
  { immediate: true },
)

const rows = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  const out: DeptNode[] = []
  const hit = (n: DeptNode): boolean => n.name.toLowerCase().includes(q) || (n.code ?? '').toLowerCase().includes(q) || n.children.some(hit)
  const walk = (n: DeptNode): void => {
    if (q && !hit(n)) return
    out.push(n)
    if (q || open.value.has(n.id)) n.children.forEach(walk)
  }
  props.store.tree.value.forEach(walk)
  return out
})

function toggle(node: DeptNode, force?: boolean): void {
  const next = new Set(open.value)
  if (force ?? !next.has(node.id)) next.add(node.id)
  else next.delete(node.id)
  open.value = next
}
</script>

<template>
  <section
    class="dept-card"
    aria-label="部门"
  >
    <header>
      <h2>部门</h2>
      <span class="tag">本系统维护</span>
      <slot name="actions" />
    </header>
    <el-input
      v-model="keyword"
      class="dept-search"
      placeholder="搜索部门"
      aria-label="搜索部门"
      clearable
    >
      <template #prefix>
        <MenuIcon
          name="search"
          :size="16"
        />
      </template>
    </el-input>
    <div
      class="dept-list"
      role="tree"
      aria-label="部门树"
    >
      <button
        v-for="n in rows"
        :key="n.id"
        type="button"
        class="dept"
        role="treeitem"
        :style="{ paddingLeft: `${8 + n.level * 16}px` }"
        :aria-level="n.level + 1"
        :aria-selected="n.id === current"
        :aria-expanded="n.children.length ? open.has(n.id) || !!keyword : undefined"
        :disabled="!n.managed"
        @click="current = n.id"
        @keydown.right.prevent="toggle(n, true)"
        @keydown.left.prevent="toggle(n, false)"
      >
        <span
          v-if="n.children.length"
          class="chev"
          :class="{ 'is-open': open.has(n.id) || !!keyword }"
          @click.stop="toggle(n)"
        ><MenuIcon
          name="chevron-right"
          :size="16"
        /></span>
        <span
          v-else
          class="chev"
        />
        <span class="name">{{ n.name }}</span>
        <span
          v-if="n.managed"
          class="count"
        >{{ n.total_count }}</span>
      </button>
      <p
        v-if="!rows.length && !store.loading.value"
        class="none"
      >
        {{ keyword ? '没有找到部门' : '没有取到部门' }}
      </p>
    </div>
    <footer v-if="selected">
      <dl class="dept-info">
        <dt>部门负责人</dt><dd>{{ selected.leaders[0]?.display_name ?? '未设置' }}</dd>
        <dt>部门编号</dt><dd>{{ selected.code || '—' }}</dd>
        <dt>上级部门</dt><dd>{{ selected.parent_id ? store.byId.value.get(selected.parent_id)?.name : '—' }}</dd>
      </dl>
      <div class="admins-head">
        <span>部门管理员</span>
        <slot name="admins" />
      </div>
      <div
        v-for="a in selected.admins"
        :key="a.id"
        class="admin"
      >
        <ImAvatar
          :name="a.display_name"
          :size="28"
        />
        <span :title="postOf(a) || undefined">{{ a.display_name }}<small v-if="postOf(a)">{{ postOf(a) }}</small></span>
      </div>
      <p>{{ selected.admins.length ? '' : '还没有设置。' }}部门管理员可维护本部门及下级部门的人员、审核注册申请、向本部门发布公告。</p>
    </footer>
  </section>
</template>

<style scoped>
.dept-card { flex: 0 0 256px; min-width: 0; padding: 12px 8px; display: flex; flex-direction: column; background: var(--card); border: 1px solid var(--card-ln); border-radius: var(--r-card); box-shadow: var(--card-sh); }
header { flex: none; height: 32px; padding-left: 8px; display: flex; align-items: center; gap: 8px; }
header h2 { margin: 0; font-size: 16px; line-height: 24px; font-weight: 700; }
.tag { height: 18px; margin-right: auto; padding: 0 6px; border-radius: var(--r-sm); background: var(--tg); color: var(--tg-tx); font-size: 11px; line-height: 18px; font-weight: 500; }
.dept-search { flex: none; width: auto; margin: 8px 4px; }
/* 树不撑高整行：右边表格多高它就多高，自己滚动 */
.dept-list { flex: 1 1 0; min-height: 320px; overflow: auto; display: flex; flex-direction: column; gap: 2px; }
.dept { flex: none; width: 100%; height: 36px; padding: 0 8px; border: 0; border-radius: var(--r-ctl-sm); background: none; display: flex; align-items: center; gap: 8px; font: inherit; font-size: 14px; line-height: 22px; color: var(--ink); text-align: left; cursor: pointer; }
.dept:hover:enabled:not([aria-selected='true']) { background: var(--hv); }
.dept:disabled { color: var(--ink3); cursor: default; }
.dept[aria-selected='true'] { background: var(--bl-bg); color: var(--link); font-weight: 500; }
.chev { flex: none; width: 16px; height: 16px; display: flex; color: var(--ink3); }
.chev svg { transition: transform .15s; }
.chev.is-open svg { transform: rotate(90deg); }
.name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.count { margin-left: auto; padding-left: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); font-variant-numeric: tabular-nums; }
.dept[aria-selected='true'] :is(.chev, .count) { color: var(--link); }
.none { margin: 24px 0; text-align: center; font-size: 13px; line-height: 20px; color: var(--ink3); }
footer { flex: none; margin-top: 8px; padding: 12px 8px 4px; border-top: 1px solid var(--hl); display: flex; flex-direction: column; gap: 8px; }
footer p { margin: 0; font-size: 12px; line-height: 18px; color: var(--ink3); }
.dept-info { display: none; margin: 0 0 8px; grid-template-columns: auto minmax(0, 1fr); gap: 4px 16px; font-size: 13px; line-height: 20px; }
.dept-info dt { color: var(--ink3); }
.dept-info dd { margin: 0; }
.admins-head { min-height: 28px; display: flex; align-items: center; justify-content: space-between; font-size: 12px; line-height: 18px; font-weight: 500; letter-spacing: .08em; color: var(--ink3); }
.admin { display: flex; align-items: center; gap: 8px; font-size: 14px; line-height: 20px; }
.admin > span:last-child { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.admin small { display: block; overflow: hidden; text-overflow: ellipsis; font-size: 12px; line-height: 18px; color: var(--ink3); }
@media (min-width: 2400px) {
  .dept-card { flex-basis: 280px; }
  .dept-info { display: grid; }
}
</style>
