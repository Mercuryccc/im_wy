<script setup lang="ts">
/**
 * 选人（原型 GroupCreate 的三栏）：左边来源（组织架构树、我的群组、最近联系人），
 * 中间是当前来源里的人（点一行勾选；搜索时换成搜索结果），右边是已选的人。
 * 发起群聊（create）时本人在最上面、已勾选且不能取消，建群后是群主；
 * 给已有的群添加成员（add）时，已经在群里的人显示“已在群内”、不能选。
 * 只负责勾选和抛出事件，通讯录数据由容器传入。
 */
import { computed, ref } from 'vue'
import { primaryMembership, type OrgBook } from '@im/core'
import type { OrgContact, OrgDept } from '@im/protocol'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'

const props = defineProps<{
  mode: 'create' | 'add'
  meId: number
  /** 通讯录簿（可见的部门和人员）。 */
  book: OrgBook
  avatarOf: (userId: number) => number | undefined
  /** 最近联系人（单聊对方，按最近的消息在前）。 */
  recentIds: number[]
  /** 我在的群（发起群聊时可以从群成员里选人）。 */
  groups: Array<{ id: number; name: string }>
  /** 选中的“我的群组”的成员；没选或还没取回时为 undefined。 */
  groupContacts: OrgContact[] | undefined
  groupLoading: boolean
  /** 已在群里的人（add 模式）。 */
  exclude: number[]
}>()

const model = defineModel<number[]>({ required: true })

const emit = defineEmits<{ loadGroup: [groupId: number] }>()

/** 当前来源：org（组织架构里的某个部门）、recent、或某个群的 ID。 */
const source = ref<string>('org')
const deptId = ref<number>(rootDeptId())
const query = ref('')
/** “我的群组”展开着：列出每个群，点一个从它的成员里选。 */
const groupsOpen = ref(false)
const expanded = ref<Set<number>>(new Set(props.book.childrenOf(null).map((d) => d.id)))

function rootDeptId(): number {
  return props.book.childrenOf(null)[0]?.id ?? 0
}

const selected = computed(() => new Set(model.value))
const excludedSet = computed(() => new Set(props.exclude))
const keyword = computed(() => query.value.trim())

interface Row {
  contact: OrgContact
  excluded: boolean
}

function row(c: OrgContact): Row {
  return { contact: c, excluded: props.mode === 'add' && excludedSet.value.has(c.id) }
}

/** 中间列表里的人：搜索时是搜索结果；否则是当前来源的人。停用的、看不到的不列；发起群聊时本人在最上面单独一行，其余地方不再重复。 */
const rows = computed<Row[]>(() => {
  const hideSelf = props.mode === 'create' && !keyword.value
  const pack = (list: OrgContact[]) =>
    list.filter((u) => !u.limited && !u.disabled && (!hideSelf || u.id !== props.meId)).map(row)
  if (keyword.value) return pack(props.book.search(keyword.value))
  if (source.value === 'recent') {
    const seen = new Set<number>()
    const list: OrgContact[] = []
    for (const id of props.recentIds) {
      const user = props.book.user(id)
      if (user && !seen.has(id)) {
        seen.add(id)
        list.push(user)
      }
    }
    return pack(list)
  }
  if (source.value.startsWith('g')) return pack(props.groupContacts ?? [])
  return pack(props.book.membersOf(deptId.value))
})

/** 标题上的人数：发起群聊时本人单独在最上面，属于这个部门或群的也算上，和左侧的数一致。 */
const total = computed(() => {
  const withMe =
    props.mode === 'create' && !keyword.value && !!props.book.me &&
    (source.value.startsWith('g') ? !!props.groupContacts : source.value === 'org' && props.book.membersOf(deptId.value).some((u) => u.id === props.meId))
  return rows.value.length + (withMe ? 1 : 0)
})

/** 左侧的部门树（只列展开的节点）。 */
const tree = computed(() => {
  const out: Array<{ dept: OrgDept; level: number }> = []
  const walk = (parentId: number | null, level: number) => {
    for (const dept of props.book.childrenOf(parentId)) {
      out.push({ dept, level })
      if (expanded.value.has(dept.id)) walk(dept.id, level + 1)
    }
  }
  walk(null, 0)
  return out
})

const currentDept = computed(() => props.book.dept(deptId.value))
const currentGroup = computed(() => props.groups.find((g) => `g${g.id}` === source.value))

/** 中间一栏的标题：现在列的是哪里的人。 */
const heading = computed(() => {
  if (keyword.value) return '搜索结果'
  if (source.value === 'recent') return '最近联系人'
  return currentGroup.value?.name ?? currentDept.value?.name ?? '组织架构'
})

/** 部门（含下级）的人数：接口给的 member_count，没有时按通讯录簿数。 */
function deptCount(dept: OrgDept): number {
  return dept.member_count || props.book.memberCount(dept.id)
}

function titleOf(c: OrgContact): string {
  const membership = primaryMembership(c)
  const deptName = membership ? props.book.dept(membership.dept_id)?.name : undefined
  return membership?.title || deptName || ''
}

function subtitleOf(c: OrgContact): string {
  if (c.id === props.meId) return props.mode === 'create' ? '建群后是群主' : ''
  return titleOf(c)
}

function toggleExpand(id: number): void {
  const next = new Set(expanded.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  expanded.value = next
}

function pickDept(id: number): void {
  source.value = 'org'
  deptId.value = id
}

function pickSource(key: string): void {
  query.value = ''
  source.value = key
  if (key.startsWith('g')) {
    const id = Number(key.slice(1))
    emit('loadGroup', id)
  }
}

function toggle(id: number): void {
  if (props.mode === 'create' && id === props.meId) return
  if (excludedSet.value.has(id) && props.mode === 'add') return
  const set = new Set(model.value)
  if (set.has(id)) set.delete(id)
  else set.add(id) // 群人数上限由后台设置，超了由服务端拒绝
  model.value = [...set]
}

function titleOfSelected(id: number): string {
  const user = props.book.user(id)
  return user?.display_name ?? '某同事'
}
</script>

<template>
  <div
    class="gcb"
    :class="{ slim: mode === 'add' }"
  >
    <div class="gcl">
      <label class="srch">
        <ImIcon
          name="search"
          :size="16"
        />
        <span class="sr">搜索人员</span>
        <input
          v-model="query"
          type="search"
          placeholder="姓名、拼音或工号"
        >
      </label>
      <div
        v-if="!keyword"
        class="gct"
      >
        <span class="lb">组织架构</span>
        <button
          v-for="node in tree"
          :key="node.dept.id"
          type="button"
          class="org"
          :style="{ paddingLeft: `${8 + node.level * 20}px` }"
          :aria-current="source === 'org' && node.dept.id === deptId ? 'true' : undefined"
          @click="pickDept(node.dept.id)"
        >
          <span
            class="cs"
            role="button"
            :tabindex="book.childrenOf(node.dept.id).length ? 0 : undefined"
            :aria-label="expanded.has(node.dept.id) ? '收起' : '展开'"
            @click.stop="book.childrenOf(node.dept.id).length && toggleExpand(node.dept.id)"
          >
            <ImIcon
              v-if="book.childrenOf(node.dept.id).length"
              :name="expanded.has(node.dept.id) ? 'chevron-down' : 'chevron-right'"
              :size="14"
            />
          </span>
          <span class="ell">{{ node.dept.name }}</span>
          <span class="oc num">{{ deptCount(node.dept) }}</span>
        </button>
      </div>
      <div
        v-if="!keyword && (groups.length || recentIds.length)"
        class="gct"
      >
        <span class="lb">也可以从</span>
        <template v-if="groups.length">
          <button
            type="button"
            class="org"
            :aria-expanded="groupsOpen"
            @click="groupsOpen = !groupsOpen"
          >
            <ImIcon
              name="contacts"
              :size="16"
            />
            <span class="ell">我的群组</span>
            <ImIcon
              class="oa"
              :name="groupsOpen ? 'chevron-down' : 'chevron-right'"
              :size="14"
            />
          </button>
          <template v-if="groupsOpen">
            <button
              v-for="g in groups"
              :key="g.id"
              type="button"
              class="org sub"
              :aria-current="source === `g${g.id}` ? 'true' : undefined"
              :title="g.name"
              @click="pickSource(`g${g.id}`)"
            >
              <span class="ell">{{ g.name }}</span>
            </button>
          </template>
        </template>
        <button
          v-if="recentIds.length"
          type="button"
          class="org"
          :aria-current="source === 'recent' ? 'true' : undefined"
          @click="pickSource('recent')"
        >
          <ImIcon
            name="history"
            :size="16"
          />
          <span class="ell">最近联系人</span>
          <ImIcon
            class="oa"
            name="chevron-right"
            :size="14"
          />
        </button>
      </div>
    </div>

    <div class="gcm">
      <div class="gch">
        <b>{{ heading }}</b>
        <span class="num">{{ total }} 人</span>
        <span class="fill" />
        <span class="gcs">点击姓名选择</span>
      </div>
      <div
        class="pkl"
        role="group"
        :aria-label="`${heading}列表`"
      >
        <div
          v-if="mode === 'create' && !keyword && book.me"
          class="pk self"
          aria-disabled="true"
        >
          <span class="bx lkd"><ImIcon
            name="check"
            :size="12"
          /></span>
          <ImFace
            :name="book.me.display_name"
            :size="32"
            :user="{ id: meId, avatar_ver: avatarOf(meId) }"
          />
          <span class="pn">{{ book.me.display_name }}（我）</span>
          <span class="pr">建群后是群主</span>
        </div>
        <button
          v-for="r in rows"
          :key="r.contact.id"
          type="button"
          class="pk"
          role="checkbox"
          :aria-checked="selected.has(r.contact.id) || (mode === 'create' && r.contact.id === meId)"
          :aria-disabled="r.excluded || (mode === 'create' && r.contact.id === meId) || undefined"
          @click="toggle(r.contact.id)"
        >
          <span
            class="bx"
            :class="{ lkd: r.excluded }"
            aria-hidden="true"
          ><ImIcon
            v-if="selected.has(r.contact.id) || r.excluded || (mode === 'create' && r.contact.id === meId)"
            name="check"
            :size="12"
          /></span>
          <ImFace
            :name="r.contact.display_name"
            :size="32"
            :user="{ id: r.contact.id, avatar_ver: avatarOf(r.contact.id) }"
          />
          <span class="pn">{{ r.contact.display_name }}<template v-if="r.contact.id === meId">（我）</template></span>
          <span class="pr">{{ r.excluded ? '已在群内' : subtitleOf(r.contact) }}</span>
        </button>
        <div
          v-if="groupLoading"
          class="gcs pk-note"
        >
          正在取群成员…
        </div>
        <div
          v-else-if="!rows.length && !(mode === 'create' && !keyword)"
          class="gcs pk-note"
        >
          {{ keyword ? '没有匹配的人' : '这里还没有可以选的人' }}
        </div>
      </div>
      <p class="gcn">
        <ImIcon
          name="info"
          :size="14"
        />
        按通讯录可见性规则，你看不到的人员不会出现在这里。
      </p>
    </div>

    <div class="gcr">
      <div class="gch">
        <b>已选</b>
        <span class="num">{{ model.length + (mode === 'create' ? 1 : 0) }} 人</span>
      </div>
      <div
        class="chl"
        aria-label="已选的人"
      >
        <div
          v-if="mode === 'create' && book.me"
          class="chp"
        >
          <ImFace
            :name="book.me.display_name"
            :size="28"
            :user="{ id: meId, avatar_ver: avatarOf(meId) }"
          />
          <span class="pn">{{ book.me.display_name }}（我）</span>
          <span class="tg">群主</span>
        </div>
        <div
          v-for="id in model"
          :key="id"
          class="chp"
        >
          <ImFace
            :name="titleOfSelected(id)"
            :size="28"
            :user="{ id, avatar_ver: avatarOf(id) }"
          />
          <span class="pn">{{ titleOfSelected(id) }}</span>
          <button
            type="button"
            class="ib sm"
            :aria-label="`移除${titleOfSelected(id)}`"
            @click="toggle(id)"
          >
            <ImIcon
              name="close"
              :size="14"
            />
          </button>
        </div>
        <div
          v-if="!model.length"
          class="gcs chp-note"
        >
          还没有选择成员
        </div>
      </div>
      <slot name="tail" />
    </div>
  </div>
</template>

<style scoped>
.gcb {
  flex: 1;
  min-height: 0;
  display: flex;
}
/* 左：来源 */
.gcl {
  flex: 0 0 248px;
  min-height: 0;
  overflow-y: auto;
  padding: 16px 12px;
  border-right: 1px solid var(--hl);
  background: var(--side);
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.gct {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.gct .lb {
  padding: 0 8px 6px;
}
.org {
  position: relative;
  height: 36px;
  padding: 0 8px;
  border: 1px solid transparent;
  border-radius: var(--r-ctl);
  background: none;
  display: flex;
  align-items: center;
  gap: 6px;
  font: inherit;
  font-size: 14px;
  line-height: 22px;
  color: var(--ink);
  text-align: left;
}
.org:hover {
  background: var(--row-hv);
}
.org.sub {
  padding-left: 30px;
}
.org > :first-child:not(.ell) {
  flex: none;
  color: var(--ink3);
}
.org .cs::after {
  content: '';
  position: absolute;
  inset: -6px -7px;
}
.org .cs {
  position: relative;
  flex: none;
  width: 14px;
  height: 16px;
  display: inline-flex;
  align-items: center;
  color: var(--ink3);
}
.org > .ell {
  flex: 1;
  min-width: 0;
}
.org .oa {
  margin-left: auto;
  flex: none;
  color: var(--ink3);
}
.oc {
  flex: none;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.org[aria-current] {
  background: var(--sel);
  border-color: var(--sel-ln);
  box-shadow: var(--sel-sh);
  font-weight: 500;
}
.org[aria-current]::before {
  content: "";
  position: absolute;
  left: -1px;
  top: 8px;
  width: 3px;
  height: 18px;
  border-radius: 0 3px 3px 0;
  background: var(--link);
}
.org[aria-current] .oc {
  color: var(--ink2);
}
/* 放在抽屉里（480 宽）：左边来源、右边人员，已选的人移到底部横排 */
.gcb.slim {
  flex-wrap: wrap;
  align-content: stretch;
}
.slim .gcl {
  flex: 0 0 196px;
}
.slim .gcl,
.slim .gcm {
  height: calc(100% - 120px);
}
.slim .gch {
  padding: 0 16px;
}
.slim .gcn {
  padding: 8px 16px;
}
.slim .gcr {
  flex: 0 0 100%;
  height: 120px;
  border-left: 0;
  border-top: 1px solid var(--hl);
}
.slim .gcr .gch {
  height: 40px;
}
.slim .chl {
  flex-flow: row wrap;
  align-content: flex-start;
  gap: 4px 8px;
  padding: 0 16px 8px;
}
.slim .chp {
  height: 36px;
  padding: 0 4px;
  background: var(--gs);
}
.slim .chp-note {
  height: auto;
  padding: 0;
  background: none;
}
/* 中：人员 */
.gcm {
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
  flex-direction: column;
}
.gch {
  flex: none;
  height: 52px;
  padding: 0 20px;
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 14px;
  line-height: 22px;
}
.gch b {
  font-weight: 700;
}
.gch .num {
  color: var(--ink3);
  font-size: 13px;
}
.gch .fill {
  flex: 1;
}
.gcs {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.pkl {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 0 12px 8px;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.pk {
  flex: none;
  height: 46px;
  padding: 0 12px;
  border: 0;
  border-radius: var(--r-ctl);
  background: none;
  display: flex;
  align-items: center;
  gap: 12px;
  text-align: left;
  color: var(--ink);
  font: inherit;
  font-size: 14px;
  line-height: 22px;
  content-visibility: auto;
  contain-intrinsic-size: 46px;
}
button.pk:not([aria-checked='true']):hover {
  background: var(--row-hv);
}
.pk[aria-checked='true'] {
  background: var(--bl-bg);
}
.pk[aria-disabled='true'] {
  cursor: default;
}
.pk .pn {
  flex: 1;
  min-width: 0;
  font-weight: 500;
}
.pk .pr {
  flex: none;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
}
.pk[aria-checked='true'] .pr {
  color: var(--ink2);
}
.pk.self {
  color: var(--ink2);
}
.pk-note {
  padding: 12px;
  content-visibility: visible;
}
.bx {
  flex: none;
  width: 16px;
  height: 16px;
  border: 1.5px solid var(--ctl-ln);
  border-radius: 4px;
  background: var(--fld);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: transparent;
}
.pk[aria-checked='true'] .bx {
  border-color: var(--bl);
  background: var(--bl);
  color: var(--on-bl);
}
.bx.lkd {
  border-color: var(--fld-dis-ln);
  background: var(--fld-dis);
  color: var(--ink3);
}
.gcn {
  flex: none;
  margin: 0;
  padding: 12px 20px;
  border-top: 1px solid var(--hl);
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.gcn > :first-child {
  flex: none;
}
/* 右：已选 */
.gcr {
  flex: 0 0 288px;
  min-height: 0;
  border-left: 1px solid var(--hl);
  background: var(--side);
  display: flex;
  flex-direction: column;
}
.gcr .gch {
  padding: 0 16px;
}
.chl {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 0 8px;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.chp {
  flex: none;
  height: 44px;
  padding: 0 4px 0 8px;
  border-radius: var(--r-ctl);
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: 14px;
  line-height: 22px;
}
.chp:hover {
  background: var(--row-hv);
}
.chp .pn {
  flex: 1;
  min-width: 0;
}
.chp .tg {
  margin-right: 8px;
}
.chp .ib {
  color: var(--ink3);
}
.chp-note {
  padding: 12px 8px;
}
/* 窗口很矮（1K 屏缩放 200%）：已选的人只留一行，把高度让给人员列表 */
@media (max-height: 599px) {
  .slim .gcl,
  .slim .gcm {
    height: calc(100% - 76px);
  }
  .slim .gcr {
    height: 76px;
  }
  .slim .gcr .gch {
    height: 32px;
  }
  .slim .gcn {
    display: none;
  }
}
</style>
