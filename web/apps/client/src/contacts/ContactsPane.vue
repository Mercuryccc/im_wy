<script setup lang="ts">
/**
 * 通讯录主区（原型 Contacts 的 .pane + 资料栏 .info）：
 * 部门头部（路径、部门负责人、含哪些下级、“进入部门群”）、按小组筛选、排序、成员表、右侧成员资料。
 * 搜索时成员表换成搜索结果（姓名、拼音、工号、分机）。
 * 不公开的字段（restricted）显示“按单位规定不公开”，没填的显示“—”；
 * 不在本人可见范围、只在同一个会话里的人（limited）只有姓名，不提供发消息。
 */
import { computed, ref, shallowRef, watch } from 'vue'
import { ApiError, membershipIn, primaryMembership } from '@im/core'
import type { OrgContact } from '@im/protocol'
import { im } from '../client'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import ImSeg from '../components/ImSeg.vue'
import { presenceOf, presenceText, presenceTone, usePresence } from '../im/presence'
import { serverDown } from '../im/direct'
import { toast } from '../im/notify'
import { avatarOf, book, bookTick, meId, openDeptGroup, openDirect, orgFailed, reloadOrg, view, sendFilesTo } from '../im/session'
import { deptId, query, selectedUserId } from './state'

const HIDDEN = '按单位规定不公开'
type Field = 'phone' | 'extension' | 'office'

const keyword = computed(() => query.value.trim())
const dept = computed(() => {
  void bookTick.value
  return deptId.value ? book.dept(deptId.value) : undefined
})
const children = computed(() => (dept.value ? book.childrenOf(dept.value.id) : []))
const subIds = computed(() => new Set(dept.value ? book.deptAndDescendants(dept.value.id) : []))
const leaderIds = computed(() => new Set(dept.value?.leader_ids ?? []))

const filter = ref('all')
const sort = ref('title')
watch(deptId, () => (filter.value = 'all'))

const segOptions = computed(() => {
  void bookTick.value
  const leaders = [...leaderIds.value].filter((id) => book.user(id) && !book.user(id)!.disabled).length
  return [
    { value: 'all', label: '全部', count: dept.value ? book.memberCount(dept.value.id) : 0 },
    ...(leaders ? [{ value: 'leaders', label: '部门领导', count: leaders }] : []),
    ...children.value.map((c) => ({ value: String(c.id), label: c.name, count: c.member_count || book.memberCount(c.id) })),
  ]
})

const searchResults = computed(() => {
  void bookTick.value
  return keyword.value ? book.search(keyword.value) : []
})

/** 成员表里的人：搜索时是搜索结果，否则是当前部门（含下级）里的人，再按小组筛选、排序。 */
const rows = computed(() => {
  void bookTick.value
  if (keyword.value) return searchResults.value
  if (!dept.value) return []
  let list = book.membersOf(dept.value.id)
  if (filter.value === 'leaders') list = list.filter((u) => leaderIds.value.has(u.id))
  else if (filter.value !== 'all') list = book.membersOf(Number(filter.value)) // 和按钮上的人数一样，含下级
  const byPinyin = (a: OrgContact, b: OrgContact) => (a.pinyin ?? '').localeCompare(b.pinyin ?? '') || a.id - b.id
  if (sort.value === 'pinyin') return [...list].sort(byPinyin)
  if (sort.value === 'online') {
    const rank = (u: OrgContact) => (presenceOf(u.id)?.status === 'online' ? 0 : presenceOf(u.id) ? 1 : 2)
    return [...list].sort((a, b) => rank(a) - rank(b) || byPinyin(a, b))
  }
  return list
})

const onlineCount = computed(() => rows.value.filter((u) => presenceOf(u.id)?.status === 'online').length)
usePresence(() => rows.value.map((u) => u.id))

const path = computed(() => (dept.value ? book.deptPath(dept.value.id) : []))
const headerLine = computed(() => {
  const d = dept.value
  if (!d) return ''
  const head = book.leaders(d.id)[0]
  const headText = head ? `${membershipIn(head, d.id)?.title || '部门负责人'} ${head.display_name}` : ''
  const subs = children.value.map((c) => c.name)
  const parts = [headText, subs.length ? `含${subs.join('、')}` : '']
  return parts.filter(Boolean).join(' · ')
})

function titleOf(u: OrgContact): string {
  return primaryMembership(u)?.title || ''
}

/** 成员表里显示的部门：选了小组就是那个小组。 */
const shownDeptId = computed(() => Number(filter.value) || deptId.value)
const shownDepts = computed(() => {
  void bookTick.value
  return new Set(book.deptAndDescendants(shownDeptId.value))
})

/** “职务”列：在显示的部门里的职务，不在这一级就用在它下级里的（一人多部门，主部门优先）；搜索结果没有当前部门，用主部门的。 */
function rowTitle(u: OrgContact): string {
  if (keyword.value) return titleOf(u)
  const below = (u.depts ?? []).filter((m) => shownDepts.value.has(m.dept_id))
  const at = membershipIn(u, shownDeptId.value) ?? below.find((m) => m.primary) ?? below[0]
  return at ? at.title || '' : titleOf(u)
}

/** “小组”列：部门领导 / 所在下级部门 / 部门直属；搜索结果里显示所在部门。 */
function groupLabel(u: OrgContact): string {
  if (keyword.value) return primaryMembership(u) ? (book.dept(primaryMembership(u)!.dept_id)?.name ?? '') : ''
  if (leaderIds.value.has(u.id)) return '部门领导'
  const sub = u.depts?.find((m) => m.dept_id !== deptId.value && subIds.value.has(m.dept_id))
  return sub ? (book.dept(sub.dept_id)?.name ?? '') : '部门直属'
}

function deptNames(u: OrgContact): string {
  return (u.depts ?? [])
    .map((m) => book.dept(m.dept_id)?.name)
    .filter(Boolean)
    .join('、')
}

function statusText(u: OrgContact): string {
  if (u.disabled) return '已停用'
  return presenceText(u.id) || '—'
}

function statusTone(u: OrgContact): string {
  return u.disabled ? 's-neu' : presenceTone(u.id)
}

function field(u: OrgContact, key: Field): string {
  if (u.limited || u.restricted?.includes(key)) return HIDDEN
  return u[key] || '—'
}

// ---- 资料栏 ----

const profile = shallowRef<OrgContact>()
const commonGroups = ref<string[]>([])

function pick(u: OrgContact): void {
  selectedUserId.value = u.id
}

watch(
  selectedUserId,
  async (id) => {
    commonGroups.value = []
    if (!id) {
      profile.value = undefined
      return
    }
    profile.value = book.user(id)
    // 打开资料卡时取最新值；没取到就沿用通讯录里的，看不到了（被隐藏、隔离、停用）就收起，不再留着旧的
    try {
      const fresh = await im.org.user(id)
      if (selectedUserId.value !== id) return
      profile.value = fresh
    } catch (e) {
      if (e instanceof ApiError && e.code === 'not_found' && selectedUserId.value === id) {
        selectedUserId.value = undefined
        toast('现在看不到这个人的资料了', 'warn')
        void reloadOrg()
      }
    }
    if (selectedUserId.value !== id) return
    try {
      const res = await im.convs.commonGroups({ user_id: id })
      if (selectedUserId.value === id) commonGroups.value = res.items.map((g) => g.name)
    } catch {
      /* 接口没就绪时不显示共同群组 */
    }
  },
  { immediate: true },
)

// 资料卡开着时通讯录同步了：不公开的字段、停用跟着变；看不到这个人了就收起
watch(bookTick, () => {
  if (!selectedUserId.value) return
  const now = book.user(selectedUserId.value)
  if (now) profile.value = now
  else selectedUserId.value = undefined
})

const isMe = computed(() => selectedUserId.value === meId.value)
const canMessage = computed(() => !!profile.value && !profile.value.limited && !profile.value.disabled && !isMe.value)

function openSettings(): void {
  view.value = 'settings'
}

const orgMissing = orgFailed
</script>

<template>
  <div
    v-if="orgMissing"
    class="pane"
  >
    <div class="emp pane-empty">
      <span class="empi"><ImIcon
        name="contacts"
        :size="28"
      /></span>
      <b>通讯录还没有取到</b>
      <p>接口就绪后会自动同步；也可以点左侧的“重新读取”。</p>
    </div>
  </div>

  <template v-else>
    <main class="pane contacts-pane">
      <header
        v-if="keyword"
        class="pnh"
      >
        <div class="tt">
          <h2>搜索结果<span class="cnt num">{{ rows.length }} 人</span></h2>
          <p>通讯录里匹配“{{ keyword }}”的人</p>
        </div>
      </header>
      <header
        v-else
        class="pnh"
      >
        <div class="tt">
          <h2>{{ dept?.name ?? '通讯录' }}<span class="cnt num">{{ dept ? book.memberCount(dept.id) : 0 }} 人</span></h2>
          <p>
            {{ [...path.map((d) => d.name)].join(' / ') }}<template v-if="headerLine">
              · {{ headerLine }}
            </template>
          </p>
        </div>
        <div
          v-if="dept?.group_conv_id"
          class="act"
        >
          <button
            type="button"
            class="btn"
            @click="openDeptGroup(dept.id)"
          >
            <ImIcon
              name="chat"
              :size="16"
            />
            进入部门群
          </button>
        </div>
      </header>

      <div class="pnb">
        <div
          v-if="!keyword"
          class="tlb"
        >
          <ImSeg
            v-model="filter"
            :options="segOptions"
            aria-label="按小组筛选"
          />
          <span class="fill" />
          <span class="sel">
            <select
              v-model="sort"
              class="ipt ipt-sm"
              aria-label="排序"
            >
              <option value="title">
                按职务排序
              </option>
              <option value="pinyin">
                按姓名拼音
              </option>
              <option value="online">
                在线的排前面
              </option>
            </select>
            <ImIcon
              name="chevron-down"
              :size="16"
            />
          </span>
        </div>

        <section
          class="card tblw mt"
          aria-label="成员"
        >
          <div class="tsc">
            <table class="tbl ct">
              <thead>
                <tr>
                  <th
                    scope="col"
                    class="w-n"
                  >
                    姓名
                  </th>
                  <th
                    scope="col"
                    class="w-t"
                  >
                    职务
                  </th>
                  <th
                    scope="col"
                    class="w-g"
                  >
                    小组
                  </th>
                  <th
                    scope="col"
                    class="w-s"
                  >
                    状态
                  </th>
                  <th
                    scope="col"
                    class="w-e"
                  >
                    分机
                  </th>
                  <th scope="col">
                    办公室
                  </th>
                </tr>
              </thead>
              <tbody>
                <tr
                  v-for="u in rows"
                  :key="u.id"
                  :aria-selected="u.id === selectedUserId"
                  @click="pick(u)"
                >
                  <td>
                    <button
                      type="button"
                      class="who"
                      @click.stop="pick(u)"
                    >
                      <ImFace
                        :name="u.display_name"
                        :size="32"
                        :user="{ id: u.id, avatar_ver: avatarOf(u.id) }"
                      />
                      <span class="wn">
                        <b>{{ u.display_name }}</b>
                        <span
                          v-if="u.id === meId"
                          class="tg"
                        >我</span>
                      </span>
                    </button>
                  </td>
                  <td :title="rowTitle(u)">
                    {{ rowTitle(u) || '—' }}
                  </td>
                  <td class="c-ink2">
                    {{ groupLabel(u) || '—' }}
                  </td>
                  <td>
                    <span
                      class="stx"
                      :class="statusTone(u)"
                    ><i />{{ statusText(u) }}</span>
                  </td>
                  <td class="num">
                    {{ field(u, 'extension') }}
                  </td>
                  <td class="c-ink2">
                    {{ field(u, 'office') }}
                  </td>
                </tr>
              </tbody>
            </table>
            <div
              v-if="!rows.length"
              class="emp"
            >
              <span class="empi"><ImIcon
                name="search"
                :size="28"
              /></span>
              <b>{{ keyword ? '没有匹配的人' : '这个部门还没有可显示的人' }}</b>
              <p>{{ keyword ? '换个姓名、拼音、工号或分机试试' : '' }}</p>
            </div>
          </div>
          <div class="tfo">
            <span class="num">共 {{ rows.length }} 人{{ serverDown ? '' : ` · 在线 ${onlineCount} 人` }}</span>
            <span class="c-ink3">{{ rows.length > 18 ? '向下滚动查看其余成员' : '' }}</span>
          </div>
        </section>
      </div>
    </main>

    <aside
      v-if="profile"
      class="info pf"
      aria-label="成员资料"
    >
      <div class="inh">
        <h2>成员资料</h2>
      </div>
      <div class="ibody">
        <div class="hero">
          <ImFace
            :name="profile.display_name"
            :size="72"
            class="hav"
            :user="{ id: profile.id, avatar_ver: avatarOf(profile.id) }"
          />
          <h3>
            {{ profile.display_name }}
            <span
              v-if="isMe"
              class="tg"
            >我</span>
            <span
              v-else-if="profile.disabled"
              class="tg"
            >已停用</span>
          </h3>
          <span class="hsub">{{ [titleOf(profile), deptNames(profile)].filter(Boolean).join(' · ') || '—' }}</span>
          <span
            v-if="!profile.limited"
            class="stx"
            :class="statusTone(profile)"
          ><i />{{ statusText(profile) }}</span>
        </div>
        <div class="hact">
          <button
            v-if="isMe"
            type="button"
            class="btn btn-p"
            @click="openSettings"
          >
            <ImIcon
              name="user"
              :size="16"
            />
            我的资料
          </button>
          <template v-else-if="canMessage">
            <button
              type="button"
              class="btn btn-p"
              @click="selectedUserId && openDirect(selectedUserId)"
            >
              <ImIcon
                name="chat"
                :size="16"
              />
              发消息
            </button>
            <button
              type="button"
              class="btn"
              @click="selectedUserId && sendFilesTo(selectedUserId)"
            >
              <ImIcon
                name="send-file"
                :size="16"
              />
              发文件
            </button>
          </template>
        </div>
        <section class="card sec">
          <div class="sech">
            <span class="lb">资料</span>
          </div>
          <dl class="kvs">
            <dt>部门</dt>
            <dd>{{ profile.limited ? HIDDEN : deptNames(profile) || '—' }}</dd>
            <dt>工号</dt>
            <dd class="num">
              {{ profile.limited ? HIDDEN : profile.username || '—' }}
            </dd>
            <dt>分机</dt>
            <dd class="num">
              {{ field(profile, 'extension') }}
            </dd>
            <dt>手机</dt>
            <dd class="num">
              {{ field(profile, 'phone') }}
            </dd>
            <dt>办公室</dt>
            <dd>{{ field(profile, 'office') }}</dd>
            <dt>账号</dt>
            <dd>本系统账号</dd>
          </dl>
        </section>
        <section
          v-if="!profile.limited"
          class="card sec"
        >
          <div class="sech">
            <span class="lb">共同群组</span>
          </div>
          <p class="gtx">
            {{ commonGroups.length ? commonGroups.join('、') : (isMe ? '—' : '还没有共同的群') }}
          </p>
        </section>
        <p class="pfn">
          <ImIcon
            name="lock"
            :size="14"
          />
          <span>手机号按单位规定脱敏显示；看不到的字段由管理员在可见性规则里设置。</span>
        </p>
      </div>
    </aside>
  </template>
</template>

<style scoped>
.pane-empty {
  align-items: center;
  justify-content: center;
}
.pnh h2 .cnt {
  font-size: 13px;
  line-height: 20px;
  font-weight: 400;
  letter-spacing: 0;
  color: var(--ink3);
}
.pnb > :not(.mt) {
  flex: none;
}
.contacts-pane .pnb {
  overflow: hidden;
}
.tlb {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}
.tlb :deep(.seg .num) {
  color: var(--ink3);
  font-weight: 400;
}
.tlb :deep(.seg [aria-pressed='true'] .num) {
  color: var(--ink2);
}
.tlb .sel {
  width: 152px;
}
.tlb .sel select {
  width: 100%;
}
.fill {
  flex: 1;
}
/* 成员表：卡片占满剩余高度，表体在卡片里滚动；底栏 48 */
.mt {
  container-type: inline-size;
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}
.tsc {
  flex: 1;
  min-height: 0;
  overflow: auto;
}
.ct {
  table-layout: fixed;
}
.ct thead th {
  position: sticky;
  top: 0;
  z-index: 1;
}
.ct th:first-child,
.ct td:first-child {
  padding-left: 20px;
}
.w-n {
  width: 240px;
}
.w-t {
  width: 168px;
}
.w-g {
  width: 168px;
}
.w-s {
  width: 240px;
}
.w-e {
  width: 104px;
}
/* 窗口窄、又打开了成员资料：依次收起办公室、小组、分机（资料里都有），姓名、职务和状态始终放得下 */
@container (max-width: 1000px) {
  .ct tr > :nth-child(6) {
    display: none;
  }
}
@container (max-width: 880px) {
  .ct tr > :nth-child(3) {
    display: none;
  }
}
@container (max-width: 700px) {
  .ct tr > :nth-child(5) {
    display: none;
  }
  .w-n {
    width: 208px;
  }
  .w-t {
    width: 136px;
  }
  .w-s {
    width: auto;
  }
}
.ct tbody tr {
  cursor: pointer;
  content-visibility: auto;
  contain-intrinsic-size: auto 52px;
}
.ct td {
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.who {
  max-width: 100%;
  padding: 0;
  border: 0;
  background: none;
  display: flex;
  align-items: center;
  gap: 12px;
  color: var(--ink);
  text-align: left;
}
.wn {
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 8px;
}
.wn b {
  font-weight: 500;
}
.ct .stx {
  font-size: 13px;
}
.tfo {
  flex: 0 0 48px;
  padding: 0 20px;
  border-top: 1px solid var(--hl);
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink2);
}
/* 成员资料（信息栏 360，1K 以下 320） */
.pf {
  flex-basis: 360px;
}
.tnr .pf {
  flex-basis: 320px;
}
.pf .ibody {
  overflow-y: auto;
  gap: 16px;
  padding: 24px 20px 20px;
}
.pf .ibody > * {
  flex: none;
}
.hero {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 4px;
  text-align: center;
}
.hero .hav {
  margin-bottom: 8px;
}
.hero h3 {
  margin: 0;
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 18px;
  line-height: 24px;
  font-weight: 700;
}
.hsub {
  font-size: 13px;
  line-height: 20px;
  color: var(--ink2);
}
.hero .stx {
  margin-top: 4px;
  gap: 6px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink2);
}
.hero .stx i {
  width: 6px;
  height: 6px;
}
.hact {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}
.hact .btn {
  height: 36px;
}
.hact .btn:not(.btn-p) > :first-child {
  color: var(--ink3);
}
.hact .btn:only-child {
  grid-column: 1 / -1;
}
.kvs {
  margin: 0;
  display: grid;
  grid-template-columns: 56px minmax(0, 1fr);
  column-gap: 12px;
  row-gap: 10px;
  font-size: 13px;
  line-height: 20px;
}
.kvs dt {
  color: var(--ink3);
}
.kvs dd {
  margin: 0;
  color: var(--ink);
  min-width: 0;
}
.gtx {
  margin: 0;
  font-size: 13px;
  line-height: 22px;
  color: var(--ink);
}
.pfn {
  margin: auto 0 0;
  display: flex;
  align-items: flex-start;
  gap: 8px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.pfn > :first-child {
  flex: none;
  margin-top: 2px;
}
@media (max-width: 1100px) {
  .tlb :deep(.seg) {
    max-width: 100%;
    overflow-x: auto;
    scrollbar-width: none;
  }
}
</style>
