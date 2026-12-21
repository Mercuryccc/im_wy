<script setup lang="ts">
/**
 * 聊天区（sheet 里的 .pane）：头部（头像、标题、副标题、操作）+ 群公告条 + 消息流 + 输入区（或只读提示），
 * 群聊右侧可以展开群信息栏，“更多”打开群设置抽屉。
 * 这是接 session 的容器：打开的会话、消息、成员、已读快照都从这里拿，动作也从这里发。
 * 已读：可见区域里最大的序号上报（页面可见时才算看过）；离开会话、页面隐藏由 session 补报。
 */
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { conversationTitle, primaryMembership, readonlyText, type StoredConversation, type StoredMessage } from '@im/core'
import type { ConvNotice } from '@im/protocol'
import { im } from '../client'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import { toast } from '../im/notify'
import { prefs } from '../im/prefs'
import { presenceText, usePresence } from '../im/presence'
import {
  activeCaps,
  activeConversation,
  activeMembers,
  activeMessages,
  activeReads,
  aiAppId,
  avatarOf,
  book,
  engine,
  hasOlder,
  loadOlder,
  locateMessage,
  locateTarget,
  meId,
  names,
  openSearch,
  originalText,
  recall,
  remindUnread,
  resend,
  sendText,
  setMuted,
  setPinned,
} from '../im/session'
import Composer from './Composer.vue'
import GroupInfoPanel from './GroupInfoPanel.vue'
import MessageRow from './MessageRow.vue'
import VirtualList from './VirtualList.vue'
import { buildRows, type MessageVM } from './rows'
import GroupSettingsDrawer from '../groups/GroupSettingsDrawer.vue'

const conv = activeConversation
const caps = activeCaps
const convId = computed(() => conv.value?.id ?? 0)

// “今天 / 昨天”、能否提醒未读都跟当前时间有关：每分钟重算一次
const wallNow = ref(Date.now())
let clock: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  clock = setInterval(() => (wallNow.value = Date.now()), 60_000)
})
onBeforeUnmount(() => {
  if (clock) clearInterval(clock)
})

const rows = computed(() =>
  buildRows(activeMessages.value, {
    meId: meId.value,
    nameOf: names.value.nameOf,
    roleOf: names.value.roleOf,
    caps: caps.value,
    reads: activeReads.value,
    serverNow: im.serverNow(),
    wallNow: wallNow.value,
    originalText,
  }),
)

function rowKey(row: (typeof rows.value)[number]): string {
  return row.key
}

// ---- 滚动、定位、已读 ----

const list = ref<{ scrollToBottom: () => void }>()
const targetKey = computed(() => locateTarget.value?.key)
const highlightKey = ref<string | undefined>()
const atBottom = ref(true)
const unseen = ref(0)
let loadingOlder = false

watch(locateTarget, (t) => (highlightKey.value = t?.key))

function onReached(key: string): void {
  locateTarget.value = undefined
  setTimeout(() => {
    if (highlightKey.value === key) highlightKey.value = undefined
  }, 2200)
}

function onBottom(value: boolean): void {
  atBottom.value = value
  if (value) unseen.value = 0
}

watch(
  () => rows.value.at(-1)?.key,
  (key, old) => {
    if (key && key !== old && !atBottom.value) unseen.value++
  },
)

async function onReachTop(): Promise<void> {
  if (loadingOlder || !hasOlder.value) return
  loadingOlder = true
  try {
    await loadOlder()
  } finally {
    loadingOlder = false
  }
}

/** 可见范围里最大的序号：页面可见时才算看过，上报已读。 */
function onRange(first: number, last: number): void {
  if (document.visibilityState !== 'visible') return
  const current = conv.value
  if (!current) return
  let max = 0
  for (let i = first; i <= last; i++) {
    const row = rows.value[i]
    if (row?.kind === 'message' && row.seq !== undefined && row.seq > max) max = row.seq
  }
  if (max > (current.read_seq ?? 0)) engine.markRead(current.id, max)
}

function scrollBottom(): void {
  list.value?.scrollToBottom()
}

// ---- 头部 ----

const peerId = computed(() => (conv.value?.type === 'direct' ? conv.value.peer_user?.id : undefined))
usePresence(() => (peerId.value !== undefined ? [peerId.value] : []))

const readonlyLabel = computed(() => readonlyText(caps.value?.readonlyReason))

const subtitle = computed(() => {
  const c = conv.value
  if (!c) return ''
  switch (c.type) {
    case 'group':
      // 已退出、被移出、已解散：人数没有意义（解散后是 0），只说明现状
      if (caps.value && !caps.value.active) return readonlyLabel.value ?? '群聊'
      return `${c.member_count ?? activeMembers.value.length} 人 · ${caps.value?.isDeptGroup ? '部门群' : '群聊'}`
    case 'direct': {
      const user = c.peer_user ? book.user(c.peer_user.id) : undefined
      const membership = user ? primaryMembership(user) : undefined
      const parts = [membership ? book.dept(membership.dept_id)?.name : undefined, membership?.title].filter(Boolean)
      return parts.join(' · ') || (c.peer_user ? presenceText(c.peer_user.id) : '')
    }
    case 'self':
      return '在本机和手机之间传文件'
    default:
      return c.peer_app_id !== undefined && c.peer_app_id === aiAppId.value ? 'AI 助手' : '应用通知'
  }
})

function faceShape(c: StoredConversation | undefined): 'person' | 'square' | 'ai' | 'file' {
  if (!c) return 'square'
  if (c.type === 'direct') return 'person'
  if (c.type === 'self') return 'file'
  if (c.type === 'app' && c.peer_app_id === aiAppId.value) return 'ai'
  return 'square'
}

const notice = computed(() => (conv.value?.notice ? (conv.value.notice as ConvNotice) : undefined))

function pending(label: string): void {
  toast(`「${label}」还没有开放`)
}

// ---- 群信息栏、群设置 ----

const showInfo = ref(true)
const settingsOpen = ref(false)
const settingsTab = ref<'members' | 'robots' | 'settings'>('members')

watch(
  () => conv.value?.id,
  () => {
    showInfo.value = true
    settingsOpen.value = false
  },
)

function openSettings(tab: 'members' | 'robots' | 'settings' = 'members'): void {
  settingsTab.value = tab
  settingsOpen.value = true
}

// ---- 发送 ----

const composer = ref<{ setText: (text: string) => void; focus: () => void }>()
const quoteMsg = shallowRef<StoredMessage>()
const quoteVm = computed<MessageVM | null>(() => {
  const msg = quoteMsg.value
  if (!msg) return null
  const row = rows.value.find((r) => r.key === msg.id)
  return row?.kind === 'message' ? row : null
})

async function onSend(text: string, opts: { mentions: number[]; mentionAll: boolean }): Promise<void> {
  await sendText(text, { ...opts, quote: quoteMsg.value })
  quoteMsg.value = undefined
  scrollBottom()
}

function startQuote(vm: MessageVM): void {
  quoteMsg.value = activeMessages.value.find((m) => m.id === vm.key)
  composer.value?.focus()
}

function reedit(text: string): void {
  composer.value?.setText(text)
}

</script>

<template>
  <template v-if="conv">
    <main class="pane chat-pane">
      <header class="pnh">
        <ImFace
          :name="conversationTitle(conv)"
          :shape="faceShape(conv)"
          :size="40"
          :user="peerId !== undefined ? { id: peerId, avatar_ver: avatarOf(peerId) } : undefined"
        />
        <div class="tt">
          <h2>
            {{ conversationTitle(conv) }}
            <ImIcon
              v-if="conv.muted"
              name="mute"
              :size="16"
              aria-label="已免打扰"
            />
          </h2>
          <p class="num">
            {{ subtitle }}
          </p>
        </div>
        <div
          v-if="caps?.isGroup"
          class="act cha"
        >
          <button
            type="button"
            class="btn"
            @click="pending('总结未读')"
          >
            <ImIcon
              name="spark"
              :size="16"
            />
            总结未读
          </button>
          <button
            type="button"
            class="ib"
            aria-label="搜索聊天记录"
            title="搜索聊天记录"
            @click="openSearch({ convId })"
          >
            <ImIcon
              name="search"
              :size="20"
            />
          </button>
          <button
            type="button"
            class="ib"
            :aria-label="showInfo ? '收起群信息' : '展开群信息'"
            :title="showInfo ? '收起群信息' : '展开群信息'"
            :aria-pressed="showInfo"
            @click="showInfo = !showInfo"
          >
            <ImIcon
              name="info"
              :size="20"
            />
          </button>
          <button
            type="button"
            class="ib"
            aria-label="更多"
            title="群设置"
            @click="openSettings('members')"
          >
            <ImIcon
              name="more"
              :size="20"
            />
          </button>
        </div>
      </header>

      <div
        v-if="notice?.text"
        class="ntc"
        :title="notice.text"
      >
        <ImIcon
          name="notice-horn"
          :size="16"
        />
        <span class="lb">群公告</span>
        <span class="ell">{{ notice.text }}</span>
      </div>

      <div
        v-if="conv.mute_all && caps?.canSend"
        class="ntc"
      >
        <ImIcon
          name="info"
          :size="16"
        />
        <span class="ell">全员禁言中，只有群主和群管理员可以发言</span>
      </div>

      <div class="cbody">
        <VirtualList
          :key="conv.id"
          ref="list"
          :items="rows"
          :item-key="rowKey"
          :estimate="72"
          :target-key="targetKey"
          class="stream"
          @reach-top="onReachTop"
          @range="onRange"
          @bottom="onBottom"
          @reached="onReached"
        >
          <template #default="{ item }">
            <MessageRow
              :vm="item"
              :avatar-of="avatarOf"
              :name-of="names.nameOf"
              :highlight="item.key === highlightKey"
              :now="wallNow"
              @quote="startQuote"
              @recall="(vm) => recall(convId, vm.key)"
              @reedit="reedit"
              @resend="(vm) => resend(convId, vm.key)"
              @remind="(vm) => remindUnread(vm.key, vm.read?.unread)"
              @locate="(seq, msgId) => locateMessage(convId, seq, msgId)"
              @pending="pending"
            />
          </template>
        </VirtualList>
        <button
          v-if="unseen"
          type="button"
          class="new-msgs num"
          @click="scrollBottom"
        >
          <ImIcon
            name="chevron-down"
            :size="16"
          />
          {{ unseen }} 条新消息
        </button>
      </div>

      <Composer
        v-if="caps?.canSend"
        ref="composer"
        :members="caps.isGroup ? activeMembers : []"
        :name-of="names.nameOf"
        :avatar-of="avatarOf"
        :can-mention-all="!!caps?.canMentionAll"
        :quote="quoteVm"
        :send-key="prefs.sendKey"
        @send="onSend"
        @cancel-quote="quoteMsg = undefined"
        @pending="pending"
      />
      <div
        v-else
        class="cmp"
      >
        <div
          class="cbox ro"
          role="status"
        >
          <ImIcon
            :name="caps?.isGroup ? 'lock' : 'info'"
            :size="16"
          />
          <span>{{ readonlyLabel || '这个会话不能发消息' }}</span>
        </div>
      </div>

      <GroupSettingsDrawer
        v-if="settingsOpen"
        :conv-id="conv.id"
        :initial-tab="settingsTab"
        @close="settingsOpen = false"
      />
    </main>

    <GroupInfoPanel
      v-if="showInfo && caps?.isGroup"
      :conv="conv"
      :caps="caps"
      :members="activeMembers"
      :name-of="names.nameOf"
      :avatar-of="avatarOf"
      @close="showInfo = false"
      @edit-notice="openSettings('settings')"
      @manage="openSettings('members')"
      @update:muted="setMuted(convId, $event)"
      @update:pinned="setPinned(convId, $event)"
      @pending="pending"
    />
  </template>
</template>

<style scoped>
.pnh h2 > :last-child {
  color: var(--ink3);
}
.cha {
  gap: 4px;
}
.cha .btn {
  margin-right: 8px;
}
.ntc {
  flex: 0 0 40px;
  padding: 0 24px;
  border-bottom: 1px solid var(--hl);
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink2);
}
.ntc > :first-child {
  flex: none;
  color: var(--ink3);
}
.ntc .lb {
  margin-right: 4px;
}
.cbody {
  position: relative;
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}
/* 消息流：顶部 16px 渐隐（原型 .stream） */
.cbody :deep(.vl) {
  padding: 16px 0;
  -webkit-mask-image: linear-gradient(180deg, transparent 0, #000 16px);
  mask-image: linear-gradient(180deg, transparent 0, #000 16px);
}
.new-msgs {
  position: absolute;
  left: 50%;
  bottom: 12px;
  transform: translateX(-50%);
  height: 28px;
  padding: 0 12px 0 8px;
  border: 1px solid var(--btn-ln);
  border-radius: var(--r-pill);
  background: var(--ovl);
  box-shadow: 0 0 0 1px var(--ovl-ln), var(--pop-sh);
  color: var(--link);
  font-size: 13px;
  line-height: 20px;
  font-weight: 500;
  display: inline-flex;
  align-items: center;
  gap: 4px;
}
.cbox.ro {
  flex-direction: row;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
  cursor: not-allowed;
}
.cbox.ro > :first-child {
  color: var(--ink3);
}
</style>
