<script setup lang="ts">
/**
 * 通讯录的二级栏（原型 Contacts 的 .cl）：标题 + 搜索 + 组织架构树 + 我的群组 + AI 助手（同手机端）+ 说明。
 * 部门树按 parent_id 组成，默认展开前两层；当前部门是浮起卡片。搜索时树让位给主区的搜索结果。
 * 只能看到管理员允许看的部门（org.md 的可见性规则），所以树里不会有断开的枝。
 */
import { computed, ref, watch } from 'vue'
import { conversationTitle } from '@im/core'
import type { OrgDept } from '@im/protocol'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import { serverDown } from '../im/direct'
import { aiAppId, book, bookTick, myGroups, openAiEntry, openConversation, orgFailed, orgReady, reloadOrg } from '../im/session'
import { deptId, query } from './state'

const emit = defineEmits<{ createGroup: [] }>()

const expanded = ref<Set<number>>(new Set())
const retrying = ref(false)

function rootId(): number {
  return book.childrenOf(null)[0]?.id ?? 0
}

// 通讯录第一次取到（进来时已经取到也要算）或重新同步：展开前两层；选中的部门没了（可见范围调整、换了账号）就回到根部门
watch(
  [orgReady, bookTick],
  ([ready]) => {
    if (!ready) return
    if (!expanded.value.size) {
      const next = new Set<number>()
      for (const root of book.childrenOf(null)) {
        next.add(root.id)
        for (const child of book.childrenOf(root.id)) next.add(child.id)
      }
      expanded.value = next
    }
    if (!book.dept(deptId.value)) deptId.value = rootId()
  },
  { immediate: true },
)

const tree = computed(() => {
  void bookTick.value
  const out: Array<{ dept: OrgDept; level: number; hasKids: boolean }> = []
  const walk = (parentId: number | null, level: number) => {
    for (const dept of book.childrenOf(parentId)) {
      const hasKids = book.childrenOf(dept.id).length > 0
      out.push({ dept, level, hasKids })
      if (hasKids && expanded.value.has(dept.id)) walk(dept.id, level + 1)
    }
  }
  walk(null, 0)
  return out
})

const total = computed(() => {
  void bookTick.value
  return rootId() ? book.memberCount(rootId()) : 0
})

const groupRows = computed(() => myGroups.value.map((g) => ({ id: g.id, title: conversationTitle(g), count: g.member_count ?? 0, dept: g.dept_id !== undefined })))

function count(dept: OrgDept): number {
  return dept.member_count || book.memberCount(dept.id)
}

function pick(node: { dept: OrgDept; hasKids: boolean }): void {
  deptId.value = node.dept.id
  query.value = ''
  if (node.hasKids && !expanded.value.has(node.dept.id)) {
    const next = new Set(expanded.value)
    next.add(node.dept.id)
    expanded.value = next
  }
}

function toggle(node: { dept: OrgDept }): void {
  const next = new Set(expanded.value)
  if (next.has(node.dept.id)) next.delete(node.dept.id)
  else next.add(node.dept.id)
  expanded.value = next
}

async function retry(): Promise<void> {
  retrying.value = true
  await reloadOrg()
  retrying.value = false
}
</script>

<template>
  <section
    class="cl"
    aria-label="组织与群组"
  >
    <div class="clh">
      <div class="clt">
        <h1>
          通讯录<small
            v-if="total"
            class="num"
          >{{ total }} 人</small>
        </h1>
        <button
          type="button"
          class="ibd"
          aria-label="发起群聊"
          title="发起群聊"
          @click="emit('createGroup')"
        >
          <ImIcon
            name="plus"
            :size="18"
          />
        </button>
      </div>
      <label class="srch">
        <ImIcon
          name="search"
          :size="16"
        />
        <span class="sr">搜索通讯录</span>
        <input
          v-model="query"
          type="search"
          placeholder="姓名、拼音、工号或分机"
        >
      </label>
    </div>

    <div
      v-if="orgFailed"
      class="cv"
    >
      <div class="note s-warn org-note">
        <ImIcon
          name="info"
          :size="16"
        />
        <span>通讯录没有取到。</span>
        <button
          type="button"
          class="btn btn-sm"
          :disabled="retrying"
          @click="retry"
        >
          重新读取
        </button>
      </div>
    </div>

    <div
      v-else-if="!query.trim()"
      class="cv"
    >
      <span class="lb cvl">组织架构</span>
      <div
        class="tl"
        role="tree"
        aria-label="组织架构"
      >
        <button
          v-for="node in tree"
          :key="node.dept.id"
          type="button"
          class="tn"
          role="treeitem"
          :style="{ paddingLeft: `${8 + node.level * 20}px` }"
          :aria-expanded="node.hasKids ? expanded.has(node.dept.id) : undefined"
          :aria-current="node.dept.id === deptId ? 'true' : undefined"
          @click="pick(node)"
        >
          <span
            class="chv"
            role="button"
            :tabindex="node.hasKids ? 0 : undefined"
            :aria-label="expanded.has(node.dept.id) ? '收起' : '展开'"
            @click.stop="node.hasKids && toggle(node)"
          >
            <ImIcon
              v-if="node.hasKids"
              :name="expanded.has(node.dept.id) ? 'chevron-down' : 'chevron-right'"
              :size="16"
            />
          </span>
          <span class="ell">{{ node.dept.name }}</span>
          <span class="ct num">{{ count(node.dept) }}</span>
        </button>
      </div>

      <span class="lb cvl">我的群组</span>
      <div
        v-if="groupRows.length"
        class="gl"
      >
        <button
          v-for="g in groupRows"
          :key="g.id"
          type="button"
          class="cli gr"
          @click="openConversation(g.id)"
        >
          <ImFace
            :name="g.title"
            shape="square"
            :size="32"
          />
          <span class="grn">
            <b class="ell">{{ g.title }}</b>
            <small class="ell">{{ g.count }} 人 · {{ g.dept ? '部门群' : '群聊' }}</small>
          </span>
        </button>
      </div>
      <p
        v-else
        class="cvn"
      >
        还不在任何群里
      </p>
      <button
        v-if="aiAppId !== undefined"
        type="button"
        class="cli gr ai"
        :class="{ off: serverDown }"
        @click="openAiEntry"
      >
        <ImFace
          name="AI 助手"
          shape="ai"
          :size="32"
        />
        <span class="grn">
          <b class="ell">AI 助手</b>
          <small class="ell">{{ serverDown ? '恢复连接后可用' : '提问、写作、翻译' }}</small>
        </span>
        <span
          class="tg"
          :class="{ am: !serverDown }"
        >AI</span>
      </button>
      <p class="cvn">
        <ImIcon
          name="info"
          :size="14"
        />
        <span>组织架构由管理员维护；你只能看到管理员允许你看的部门和字段。</span>
      </p>
    </div>
  </section>
</template>

<style scoped>
.cl .cv {
  overflow-y: auto;
  padding-bottom: 12px;
}
.cvl {
  padding: 8px 12px 6px;
}
.gl {
  margin-bottom: 8px;
}
.tl,
.gl {
  flex: none;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.tn {
  position: relative;
  flex: none;
  width: 100%;
  height: 40px;
  padding: 0 12px 0 8px;
  border: 1px solid transparent;
  border-radius: var(--r-ctl);
  background: none;
  display: flex;
  align-items: center;
  gap: 8px;
  font: inherit;
  font-size: 14px;
  line-height: 22px;
  color: var(--ink);
  text-align: left;
}
.tn:hover {
  background: var(--hv);
}
.tn .chv::after {
  content: '';
  position: absolute;
  inset: -6px;
}
.tn .chv {
  position: relative;
  flex: none;
  width: 16px;
  height: 16px;
  display: inline-flex;
  align-items: center;
  color: var(--ink3);
}
.tn .ell {
  min-width: 0;
  flex: 1;
}
.tn .ct {
  margin-left: auto;
  padding-left: 8px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.tn[aria-current] {
  background: var(--sel);
  border-color: var(--sel-ln);
  box-shadow: var(--sel-sh);
  font-weight: 500;
}
.tn[aria-current]::before {
  content: "";
  position: absolute;
  left: -1px;
  top: 10px;
  width: 3px;
  height: 18px;
  border-radius: 0 3px 3px 0;
  background: var(--link);
}
.tn[aria-current] .ct {
  color: var(--ink2);
}
.cli.gr {
  width: 100%;
  background: none;
  text-align: left;
}
.ai.off :deep(.im-face.is-ai) {
  background: var(--gs);
  color: var(--ink3);
  box-shadow: none;
}
.cli.gr:hover {
  background: var(--hv);
}
.grn {
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.grn b {
  font-size: 14px;
  line-height: 20px;
  font-weight: 500;
}
.grn small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.cvn {
  margin: auto 12px 0;
  padding-top: 12px;
  display: flex;
  align-items: flex-start;
  gap: 8px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.cvn > :first-child {
  flex: none;
  margin-top: 2px;
}
.org-note {
  margin: 8px 4px 0;
  flex-wrap: wrap;
}
.org-note .btn {
  margin-left: auto;
}
</style>
