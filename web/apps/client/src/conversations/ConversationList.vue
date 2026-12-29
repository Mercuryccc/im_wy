<script setup lang="ts">
/**
 * 会话列表（二级栏，原型 ModeLight 的 .cl）：
 * 标题行 + 搜索 + 会话行（头像 44、标题、时间、置顶 / 免打扰图标、最后一条、未读数）。
 * 行上的操作在悬停出现的「···」菜单里：置顶、免打扰、总结未读和今天、群设置、从列表移除；“AI 助手”是全部 AI 对话的入口，没有这些操作。
 * 搜索：按标题过滤会话，从列表移除了的群也找得到；命中通讯录的人给出“发消息”的入口；还没有文件传输助手的会话时给出入口；
 * 关键词非空时给出“到搜索页搜聊天记录和文件”的入口。
 * 只负责显示和抛出事件，数据与动作在容器（MainShell）里接 session。
 */
import { computed, ref } from 'vue'
import { conversationTitle, formatListTime, isConvActive, SELF_CONV_TITLE, type StoredConversation } from '@im/core'
import type { OrgContact } from '@im/protocol'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import ImPop from '../components/ImPop.vue'
import type { ConvEntry } from '../im/session'

export interface ConvDisplay {
  title: string
  preview: string
  time: number
  mention: boolean
  /** 最后一条是自己发的，没有发出去。 */
  failed?: boolean
  /** 应用的图标。 */
  icon?: string
}

const props = defineProps<{
  entries: ConvEntry[]
  /** 本人在的、从列表移除了的群：只在搜索时列出来。 */
  unlistedGroups?: StoredConversation[]
  activeId: number
  /** 一行会话的展示数据（标题、摘要、时间、是否有人 @ 我）。 */
  display: (entry: ConvEntry) => ConvDisplay
  /** 头像版本：取不到（看不到这个人）返回 undefined。 */
  avatarOf: (userId: number) => number | undefined
  /** 本人的 ID：搜到自己时打开的是文件传输助手。 */
  meId?: number
  /** 通讯录检索（姓名、拼音、工号、分机），用于搜索框下面的人。 */
  searchContacts: (query: string) => OrgContact[]
  /** 服务器不可达（降级）时给出：局域网在线人数、群里连得上的人数、单聊里对方还没收到的条数。 */
  offline?: {
    online: number
    groupOnline: (convId: number) => { online: number; total: number } | undefined
    waiting: Map<number, number>
  }
  /** 会话总结：还不知道能不能用时没有；problem 是用不了的原因，note 是用之前要说明的。 */
  summary?: { problem?: string; note?: string }
}>()

const emit = defineEmits<{
  select: [entry: ConvEntry]
  openDirect: [userId: number]
  openSelf: []
  createGroup: []
  pin: [convId: number, pinned: boolean]
  mute: [convId: number, muted: boolean]
  groupSettings: [convId: number]
  hide: [convId: number]
  summarize: [convId: number, range: 'unread' | 'today']
  /** 到搜索页用这个关键词搜聊天记录和文件。 */
  searchMessages: [keyword: string]
}>()

const query = ref('')
const menuFor = ref<number | undefined>(undefined)

const keyword = computed(() => query.value.trim())

const filtered = computed(() => {
  const q = keyword.value.toLowerCase()
  return q ? props.entries.filter((e) => props.display(e).title.toLowerCase().includes(q)) : props.entries
})

const groupHits = computed(() => {
  const q = keyword.value.toLowerCase()
  return q ? (props.unlistedGroups ?? []).filter((g) => conversationTitle(g).toLowerCase().includes(q)) : []
})

const contactHits = computed(() => (keyword.value ? props.searchContacts(keyword.value).slice(0, 5) : []))

const selfHit = computed(
  () => !!keyword.value && !props.entries.some((e) => e.conv.type === 'self') && SELF_CONV_TITLE.includes(keyword.value),
)

const unreadText = computed(() => {
  if (props.offline?.online) return `局域网在线 ${props.offline.online} 人`
  const n = props.entries.reduce((sum, e) => sum + e.unread, 0)
  return n ? `${n} 条未读` : ''
})

function faceShape(entry: ConvEntry): 'person' | 'square' | 'ai' | 'file' {
  if (entry.kind === 'ai') return 'ai'
  switch (entry.conv.type) {
    case 'direct':
      return 'person'
    case 'self':
      return 'file'
    default:
      return 'square'
  }
}

function peer(entry: ConvEntry): { id: number; avatar_ver?: number } | undefined {
  const peerUser = entry.conv.peer_user
  return peerUser ? { id: peerUser.id, avatar_ver: props.avatarOf(peerUser.id) } : undefined
}

function tag(entry: ConvEntry): string {
  if (entry.kind === 'ai') return 'AI'
  return entry.conv.type === 'app' ? '应用' : ''
}

/** 降级时的第二行：用不了的会话、等待对方上线、群里的在线人数；其余照常显示最后一条。 */
function offlineLine(entry: ConvEntry): { text: string; icon?: 'direct' | 'clock' } | undefined {
  const off = props.offline
  if (!off) return undefined
  if (entry.kind === 'ai') return { text: '恢复连接后可用' }
  if (entry.conv.type === 'app') return { text: '服务器恢复后可用' }
  const n = off.waiting.get(entry.conv.id)
  if (n) return { text: `${n} 条消息等待对方上线`, icon: 'clock' }
  const g = entry.unread ? undefined : off.groupOnline(entry.conv.id)
  return g && { text: `直连 · ${g.online} / ${g.total} 人在线`, icon: 'direct' }
}

function isGroup(entry: ConvEntry): boolean {
  return entry.kind === 'conv' && entry.conv.type === 'group'
}

function select(entry: ConvEntry): void {
  menuFor.value = undefined
  emit('select', entry)
}

function toggleMenu(entry: ConvEntry): void {
  menuFor.value = menuFor.value === entry.conv.id ? undefined : entry.conv.id
}

function closeMenu(): void {
  menuFor.value = undefined
}
</script>

<template>
  <section
    class="cl"
    aria-label="会话列表"
  >
    <div class="clh">
      <div class="clt">
        <h1>
          消息<small
            v-if="unreadText"
            class="num"
          >{{ unreadText }}</small>
        </h1>
        <button
          type="button"
          class="ibd"
          aria-label="发起群聊"
          :aria-disabled="offline ? 'true' : undefined"
          :title="offline ? '建群需要服务器，恢复后可用' : '发起群聊'"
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
        <span class="sr">搜索会话</span>
        <input
          v-model="query"
          type="search"
          :placeholder="offline ? '搜索本机缓存的聊天记录' : '搜索联系人、群和聊天记录'"
          @keydown.esc="query = ''"
        >
      </label>
    </div>

    <div
      class="cv"
      role="list"
    >
      <div
        v-for="entry in filtered"
        :key="entry.kind === 'ai' ? 'ai' : entry.conv.id"
        role="listitem"
        class="ci"
        :class="{ un: entry.unread > 0, off: offline && (entry.kind === 'ai' || entry.conv.type === 'app') }"
        :aria-current="entry.kind === 'conv' && entry.conv.id === activeId ? 'true' : undefined"
        @contextmenu.prevent="menuFor = entry.kind === 'conv' ? entry.conv.id : undefined"
      >
        <button
          type="button"
          class="ci-main"
          @click="select(entry)"
        >
          <ImFace
            :name="display(entry).title"
            :shape="faceShape(entry)"
            :icon="display(entry).icon"
            :size="44"
            :user="peer(entry)"
          />
          <span class="cb">
            <span class="cr">
              <span class="cnw">
                <span class="cn ell">{{ display(entry).title }}</span>
                <span
                  v-if="tag(entry)"
                  class="tg"
                  :class="{ am: tag(entry) === 'AI' && !offline }"
                >{{ tag(entry) }}</span>
                <ImIcon
                  v-if="entry.kind === 'conv' && entry.conv.muted"
                  name="mute"
                  :size="14"
                  class="ico"
                  aria-label="已免打扰"
                />
              </span>
              <span class="ctm num"><ImIcon
                v-if="entry.kind === 'conv' && entry.conv.pinned"
                name="pin"
                :size="13"
                class="pin"
                aria-label="已置顶"
              />{{ formatListTime(display(entry).time) }}</span>
            </span>
            <span class="cr">
              <span
                v-if="offlineLine(entry)"
                class="cp ell num"
                :class="{ q: offlineLine(entry)!.icon === 'clock' }"
              ><ImIcon
                v-if="offlineLine(entry)!.icon"
                :name="offlineLine(entry)!.icon!"
                :size="14"
              />{{ offlineLine(entry)!.text }}</span>
              <span
                v-else
                class="cp ell"
              ><em v-if="display(entry).mention">[有人@我]</em><em v-if="display(entry).failed">[发送失败]</em> {{ display(entry).preview }}</span>
              <span
                v-if="entry.unread"
                class="bdg num"
                :class="{ mt: entry.kind === 'conv' && entry.conv.muted }"
              >{{ entry.unread > 99 ? '99+' : entry.unread }}</span>
            </span>
          </span>
        </button>
        <ImPop
          v-if="entry.kind === 'conv'"
          :open="menuFor === entry.conv.id"
          placement="bottom-end"
          role="menu"
          label="会话操作"
          focus-on-open
          @close="closeMenu"
        >
          <template #trigger>
            <button
              type="button"
              class="ib sm mo"
              aria-label="会话操作"
              aria-haspopup="menu"
              :aria-expanded="menuFor === entry.conv.id"
              @click="toggleMenu(entry)"
            >
              <ImIcon
                name="more"
                :size="18"
              />
            </button>
          </template>
          <div class="menu cv-menu">
            <button
              type="button"
              role="menuitem"
              @click="emit('pin', entry.conv.id, !entry.conv.pinned); closeMenu()"
            >
              <ImIcon
                name="pin"
                :size="16"
              />{{ entry.conv.pinned ? '取消置顶' : '置顶会话' }}
            </button>
            <button
              type="button"
              role="menuitem"
              @click="emit('mute', entry.conv.id, !entry.conv.muted); closeMenu()"
            >
              <ImIcon
                name="mute"
                :size="16"
              />{{ entry.conv.muted ? '取消消息免打扰' : '消息免打扰' }}
            </button>
            <template v-if="summary && isConvActive(entry.conv)">
              <hr>
              <template v-if="!summary.problem">
                <button
                  v-if="entry.unread"
                  type="button"
                  role="menuitem"
                  @click="emit('summarize', entry.conv.id, 'unread'); closeMenu()"
                >
                  <ImIcon
                    name="spark"
                    :size="16"
                  />总结未读
                </button>
                <button
                  type="button"
                  role="menuitem"
                  @click="emit('summarize', entry.conv.id, 'today'); closeMenu()"
                >
                  <ImIcon
                    name="spark"
                    :size="16"
                  />总结今天
                </button>
              </template>
              <p v-if="summary.problem || summary.note">
                {{ summary.problem ? `总结：${summary.problem}` : summary.note }}
              </p>
            </template>
            <template v-if="isGroup(entry)">
              <hr>
              <button
                type="button"
                role="menuitem"
                @click="emit('groupSettings', entry.conv.id); closeMenu()"
              >
                <ImIcon
                  name="more"
                  :size="16"
                />群设置…
              </button>
            </template>
            <hr>
            <button
              type="button"
              role="menuitem"
              @click="emit('hide', entry.conv.id); closeMenu()"
            >
              <ImIcon
                name="close"
                :size="16"
              />从列表移除
            </button>
          </div>
        </ImPop>
      </div>

      <div
        v-for="g in groupHits"
        :key="`g${g.id}`"
        role="listitem"
        class="ci hit"
      >
        <button
          type="button"
          class="ci-main"
          @click="emit('select', { kind: 'conv', conv: g, unread: 0 })"
        >
          <ImFace
            :name="conversationTitle(g)"
            shape="square"
            :size="44"
          />
          <span class="cb">
            <span class="cr"><span class="cnw"><span class="cn ell">{{ conversationTitle(g) }}</span></span></span>
            <span class="cr"><span class="cp ell num">{{ g.member_count ?? 0 }} 人</span></span>
          </span>
          <span class="lk">打开</span>
        </button>
      </div>

      <div
        v-for="c in contactHits"
        :key="`c${c.id}`"
        role="listitem"
        class="ci hit"
      >
        <button
          type="button"
          class="ci-main"
          @click="emit('openDirect', c.id)"
        >
          <ImFace
            :name="c.display_name"
            :size="44"
            :user="{ id: c.id, avatar_ver: avatarOf(c.id) }"
          />
          <span class="cb">
            <span class="cr">
              <span class="cnw"><span class="cn ell">{{ c.display_name }}</span><span class="tg">通讯录</span></span>
            </span>
            <span class="cr"><span class="cp ell">{{ c.username }}</span></span>
          </span>
          <span class="lk">{{ c.id === meId ? SELF_CONV_TITLE : '发消息' }}</span>
        </button>
      </div>

      <div
        v-if="selfHit"
        role="listitem"
        class="ci hit"
      >
        <button
          type="button"
          class="ci-main"
          @click="emit('openSelf')"
        >
          <ImFace
            :name="SELF_CONV_TITLE"
            shape="file"
            :size="44"
          />
          <span class="cb">
            <span class="cr"><span class="cnw"><span class="cn ell">{{ SELF_CONV_TITLE }}</span></span></span>
            <span class="cr"><span class="cp ell">在本机和手机之间传文件</span></span>
          </span>
          <span class="lk">打开</span>
        </button>
      </div>

      <div
        v-if="keyword"
        role="listitem"
        class="ci hit"
      >
        <button
          type="button"
          class="ci-main"
          @click="emit('searchMessages', keyword)"
        >
          <span
            class="go"
            aria-hidden="true"
          >
            <ImIcon
              name="search"
              :size="18"
            />
          </span>
          <span class="cb">
            <span class="cr">
              <span class="cnw"><span class="cn ell">在聊天记录和文件里搜索</span></span>
            </span>
            <span class="cr"><span class="cp ell">找到“{{ keyword }}”出现过的消息和文件</span></span>
          </span>
          <span class="lk">搜索</span>
        </button>
      </div>

      <div
        v-if="!filtered.length && !groupHits.length && !contactHits.length && !selfHit"
        class="emp cl-empty"
      >
        <span class="empi"><ImIcon
          name="chat"
          :size="28"
        /></span>
        <b>{{ keyword ? '没有匹配的会话' : '还没有会话' }}</b>
        <p>{{ keyword ? '换个关键词，或者到通讯录里找人' : '在通讯录里找人发消息，或者发起一个群聊' }}</p>
      </div>
    </div>
  </section>
</template>

<style scoped>
/* 降级时的第二行（原型 Offline） */
.cp > svg {
  margin-right: 4px;
  vertical-align: -2px;
}
.cp.q {
  color: var(--info-tx);
}
/* 降级时用不了的 AI 助手：琥珀只给能用的 */
.ci.off :deep(.im-face.is-ai) {
  background: var(--gs);
  color: var(--ink3);
  box-shadow: none;
}
.ci.off .cn {
  color: var(--ink3);
}
.ibd[aria-disabled='true'] {
  opacity: 0.45;
  cursor: not-allowed;
}
.cl .cv {
  overflow-y: auto;
  overflow-x: hidden;
  padding-bottom: 8px;
}
/* 会话行：64 高，头像 44；当前项 = 浮起白卡 + 左侧 3px 蓝条（原型 ModeLight 的 .ci） */
.ci {
  position: relative;
  width: 100%;
  flex: none;
  height: 64px;
  display: flex;
  align-items: center;
  padding: 0 4px 0 0;
  border: 1px solid transparent;
  border-radius: var(--r-card);
  background: none;
  color: var(--ink);
}
.ci[aria-current] {
  background: var(--sel);
  border-color: var(--sel-ln);
  box-shadow: var(--sel-sh);
}
.ci[aria-current]::before {
  content: "";
  position: absolute;
  left: -1px;
  top: 18px;
  width: 3px;
  height: 28px;
  border-radius: 0 3px 3px 0;
  background: var(--link);
}
.ci-main {
  flex: 1;
  min-width: 0;
  align-self: stretch;
  display: flex;
  gap: 12px;
  align-items: center;
  padding: 0 8px 0 12px;
  border: 0;
  background: none;
  text-align: left;
  color: inherit;
  border-radius: inherit;
}
/* 底色画在整行上，右端的“…”也在里面；它的菜单开着时留着，看得出是哪个会话 */
.ci:not([aria-current]):hover,
.ci:not([aria-current]):has(.mo[aria-expanded='true']) {
  background: var(--hv);
}
.cb {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.cr {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-width: 0;
}
.cnw {
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 8px;
}
.cn {
  font-size: 15px;
  line-height: 22px;
  font-weight: 500;
}
.ico {
  flex: none;
  color: var(--ink3);
}
.pin {
  flex: none;
  color: var(--am);
  margin-right: 2px;
}
.ctm {
  flex: none;
  display: flex;
  align-items: center;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.cp {
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
}
.ci.un .cp,
.ci[aria-current] .cp {
  color: var(--ink2);
}
.cp em {
  font-style: normal;
  color: var(--alert);
}
.cr .bdg {
  flex: none;
}
/* “···”：悬停、键盘聚焦或已打开时出现在右端 */
.mo {
  display: none;
  color: var(--ink3);
}
.ci:hover .mo,
.ci:focus-within .mo {
  display: inline-flex;
}
.mo[aria-expanded='true'] {
  display: inline-flex;
  background: var(--hv);
  color: var(--ink);
}
.cv-menu {
  min-width: 200px;
}
.cv-menu p {
  max-width: 200px;
  margin: 0;
  padding: 4px 12px 8px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
/* 搜索入口的占位标识 */
.go {
  flex: none;
  width: 44px;
  height: 44px;
  border-radius: 25%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--gs);
  color: var(--ink3);
}
.cl-empty {
  padding-top: 32px;
}
</style>
