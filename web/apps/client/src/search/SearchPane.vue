<script setup lang="ts">
/**
 * 搜索页（原型 Search 的主区 + 右侧上下文）：关键词、筛选（会话、发送人、时间）、各类结果的页签和数量。
 * 消息结果点一条在右侧看前后的聊天，“定位到聊天”跳到聊天区里的原消息并高亮。
 * 这是接 session 的容器：关键词和会话范围在 session（随地址栏 #/search?q=… 保留），结果从 searcher 的快照来；
 * 联系人和群不经服务端，直接在通讯录和会话列表里找；公告只在搜全部会话时有（原型没有画这个页签）。可查找的下拉、右侧上下文、提示各是一个子组件。
 * 时间、发送人只在这次搜索里有效。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, useId, watch } from 'vue'
import type { FileRef, OrgContact, SearchFileHit, SearchMessageHit, SystemContent, TextContent } from '@im/protocol'
import {
  conversationTitle,
  customTimeRange,
  dayLabel,
  fileBadge,
  formatClock,
  formatFileSize,
  formatResultTime,
  formatTotal,
  isConnected,
  isConvActive,
  keywordProblem,
  markKeyword,
  messageSummary,
  messageTime,
  plainName,
  presetTimeRange,
  primaryMembership,
  recallText,
  readonlyText,
  searchGroups,
  SELF_CONV_TITLE,
  senderLabel,
  splitHighlight,
  systemMessageText,
  type FileBadge,
  type HighlightPart,
  type SearchBucket,
  type SearchSnapshot,
  type SearchTimePreset,
  type SearchTimeRange,
  type StoredConversation,
  type StoredMessage,
  previewKind,
} from '@im/core'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import { openFiles } from '../files/links'
import { downloadFile } from '../im/transfers'
import { openPreview } from '../preview/state'
import {
  aiAppId,
  avatarOf,
  book,
  bookTick,
  connection,
  convDisplay,
  convEntries,
  unlistedGroups,
  conversationOf,
  conversationPeople,
  ensureConversation,
  loadMessageContext,
  locateMessage,
  meId,
  names,
  openConversation,
  openDirect,
  searchConvId,
  searchKeyword,
  searcher,
} from '../im/session'
import DateBox from './DateBox.vue'
import FilterPick, { type PickOption } from './FilterPick.vue'
import HighlightText from './HighlightText.vue'
import NoticeHits from './NoticeHits.vue'
import SearchContext, { type ContextMessage, type ContextOther } from './SearchContext.vue'
import SearchNotice from './SearchNotice.vue'
import { bucketNotice, degradedNotice, filesNotice, idleNotice, noticeHitsNotice, type Notice } from './notice'

type Tab = 'messages' | 'files' | 'people' | 'notices'
type Preset = SearchTimePreset | 'custom'
/** 上下文里的一条：接口的消息对象或本地库里的消息对象，用到的字段相同。 */
type AnyMessage = SearchMessageHit['message'] | StoredMessage

interface MessageRowVM {
  key: string
  convId: number
  seq: number
  msgId: string
  faceName: string
  faceShape: 'person' | 'square' | 'ai' | 'file'
  userId: number | undefined
  /** 会话名 */
  title: string
  /** 发送人；单聊显示“单聊” */
  sender: string
  time: string
  parts: HighlightPart[]
}

interface FileRowVM {
  key: string
  name: HighlightPart[]
  badge: FileBadge
  /** 在哪里 · 谁 · 什么时候。 */
  info: string
  /** 再加上大小。 */
  meta: string
  /** 正文里的命中片段（最多 2 个） */
  highlights: HighlightPart[][]
  hit: SearchFileHit
}

interface FileGroup {
  key: 'files' | 'spaces'
  /** 组名；会话内搜索只有一组，不写 */
  label: string
  rows: FileRowVM[]
  notice: Notice | undefined
  summary: string
  bucket: SearchBucket<SearchFileHit>
}

const emit = defineEmits<{ close: [] }>()

const tab = ref<Tab>('messages')
const timePreset = ref<Preset>('30d')
const customFrom = ref('')
const customTo = ref('')
const senderId = ref<number | undefined>(undefined)
const inputEl = ref<HTMLInputElement>()
const listEl = ref<HTMLElement>()
const tabsEl = ref<HTMLElement>()
const baseId = useId()
const tabId = (name: Tab): string => `${baseId}-${name}`
const panelId = `${baseId}-panel`

// ---- 范围：全部会话，还是某个会话里 ----

const scoped = computed(() => searchConvId.value !== 0)
const scopedConv = computed(() => (searchConvId.value ? conversationOf(searchConvId.value) : undefined))
const scopedTitle = computed(() => (scopedConv.value ? conversationTitle(scopedConv.value) : '这个会话'))

// ---- 结果 ----

const snapshot = shallowRef<SearchSnapshot>(searcher.current)
const unsubscribe = searcher.subscribe((s) => (snapshot.value = s))
onBeforeUnmount(unsubscribe)

/** 跟当前时间有关的文字（今天、周一）每分钟重算一次 */
const wallNow = ref(Date.now())
let clock: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  clock = setInterval(() => (wallNow.value = Date.now()), 60_000)
  // 打开搜索页先聚焦关键词；有关键词时全选，方便直接换词
  inputEl.value?.focus()
  inputEl.value?.select()
})
onBeforeUnmount(() => {
  if (clock) clearInterval(clock)
})

const keyword = computed(() => searchKeyword.value.trim())

// ---- 条件 → 搜索 ----

/** 自定义时间里填了又不是真实日期、或起始晚于截止：这时不搜。两个都空＝全部时间。 */
const rangeInvalid = computed(() => timePreset.value === 'custom' && customTimeRange(customFrom.value, customTo.value) === undefined)
const customHint = computed(() => {
  if (rangeInvalid.value) return '日期不对，或者起始日期晚于截止日期'
  return !customFrom.value && !customTo.value ? '两个日期都不填就是全部时间' : ''
})

function currentRange(): SearchTimeRange {
  if (timePreset.value !== 'custom') return presetTimeRange(timePreset.value)
  return customTimeRange(customFrom.value, customTo.value) ?? {}
}

function run(): void {
  if (rangeInvalid.value) {
    searcher.cancel()
    return
  }
  searcher.search({
    keyword: searchKeyword.value,
    convId: searchConvId.value || undefined,
    senderId: senderId.value,
    ...currentRange(),
  })
}

/** 条件没变也再搜一次（上次出错、想看有没有新的）；输入法选字按的回车不算。 */
function onEnter(e: KeyboardEvent): void {
  if (!e.isComposing) run()
}

// 会话可能不在会话列表里（从列表移除了的）：取一次资料，才写得出名字
watch(searchConvId, (id) => id && void ensureConversation(id), { immediate: true })
// 换了会话，原来选的发送人就不适用了
watch(searchConvId, () => (senderId.value = undefined))
watch([searchKeyword, searchConvId, senderId, timePreset, customFrom, customTo], run, { immediate: true })

// ---- 筛选的选项 ----

/** 限定了会话时“发送人”只能选这个会话里的人。 */
const senders = shallowRef<Array<{ id: number; name: string }>>([])
watch(
  searchConvId,
  async (convId) => {
    senders.value = []
    if (!convId) return
    const people = await conversationPeople(convId)
    if (searchConvId.value === convId) senders.value = people
  },
  { immediate: true },
)

const convSource = (query: string): PickOption[] => {
  const q = query.trim().toLowerCase()
  return convEntries.value
    .filter((e) => e.conv.id && (!q || convDisplay(e).title.toLowerCase().includes(q)))
    .map((e) => ({
      id: e.conv.id,
      label: convDisplay(e).title,
      hint: e.kind === 'ai' ? 'AI 助手' : e.conv.type !== 'group' ? '' : isConvActive(e.conv) ? `${e.conv.member_count ?? 0} 人` : readonlyText(e.conv.readonly_reason) || '群聊',
    }))
}

const senderSource = (query: string): PickOption[] => {
  void bookTick.value
  const q = query.trim().toLowerCase()
  if (searchConvId.value) {
    const byPinyin = new Set(q ? book.search(q).map((c) => c.id) : [])
    return senders.value
      .filter((p) => !q || p.name.toLowerCase().includes(q) || byPinyin.has(p.id))
      .map((p) => ({ id: p.id, label: p.name }))
  }
  return book.search(q, 30).map((c) => {
    const membership = primaryMembership(c)
    return { id: c.id, label: c.display_name, hint: membership?.title || (membership ? book.dept(membership.dept_id)?.name : '') || '' }
  })
}

const convSearchable = computed(() => convEntries.value.length > 8)
const senderSearchable = computed(() => !searchConvId.value || senders.value.length > 8)

// ---- 页签上的数量 ----

// 关键词不能搜时（空、超长）不显示数量
const messagesCount = computed(() => (searchable.value ? formatTotal(snapshot.value.messages.total, snapshot.value.messages.totalCapped) : ''))
const filesCount = computed(() => {
  const chat = snapshot.value.files.total
  const spaces = scoped.value ? undefined : snapshot.value.spaces.total
  if (!searchable.value || (chat === undefined && spaces === undefined)) return ''
  return formatTotal((chat ?? 0) + (spaces ?? 0), snapshot.value.files.totalCapped || snapshot.value.spaces.totalCapped)
})

/** 关键词能拿来搜（1–100 个字）时才在通讯录里找。 */
const searchable = computed(() => !!keyword.value && keywordProblem(keyword.value) === undefined)
const contacts = computed(() => {
  void bookTick.value
  return searchable.value ? book.search(keyword.value, 50) : []
})
const groups = computed(() => (searchable.value ? searchGroups(keyword.value, [...convEntries.value.map((e) => e.conv), ...unlistedGroups.value]) : []))
const peopleCount = computed(() => (searchable.value ? String(contacts.value.length + groups.value.length) : ''))

const noticesCount = computed(() => (searchable.value ? formatTotal(snapshot.value.notices.total, snapshot.value.notices.totalCapped) : ''))
const rangeNote = computed(() => (tab.value === 'notices' ? '只搜索发给你的和你发布的公告' : '只搜索你参与的会话，包括换新设备前的历史记录'))

// ---- 消息结果 ----

function keyOf(hit: SearchMessageHit): string {
  return `${hit.message.conv_id}:${hit.message.id}`
}

function faceShape(conv: StoredConversation | undefined): MessageRowVM['faceShape'] {
  if (!conv) return 'square'
  if (conv.type === 'direct') return 'person'
  if (conv.type === 'self') return 'file'
  if (conv.type === 'app' && conv.peer_app_id === aiAppId.value) return 'ai'
  return 'square'
}

const messageRows = computed<MessageRowVM[]>(() => {
  void bookTick.value
  void wallNow.value
  return snapshot.value.messages.items.map((hit) => {
    const msg = hit.message
    const conv = conversationOf(msg.conv_id)
    const mine = msg.sender_kind === 'user' && msg.sender_id === meId.value
    const title = conv ? conversationTitle(conv) : '会话'
    return {
      key: keyOf(hit),
      convId: msg.conv_id,
      seq: msg.seq,
      msgId: msg.id,
      faceName: title,
      faceShape: faceShape(conv),
      userId: conv?.peer_user?.id,
      title,
      sender: conv?.type === 'direct' ? '单聊' : mine ? '我' : senderLabel(msg, names.value.nameOf),
      time: formatResultTime(messageTime(msg), wallNow.value),
      parts: splitHighlight(hit.highlight),
    }
  })
})

// 结果里的会话可能不在会话列表里（已从列表移除）：资料取一次，结果行才有会话名和头像
const missingConvs = computed(() => {
  const ids = new Set<number>()
  for (const hit of snapshot.value.messages.items) ids.add(hit.message.conv_id)
  for (const hit of snapshot.value.files.items) {
    if (hit.conv_id) ids.add(hit.conv_id)
  }
  return [...ids].filter((id) => !conversationOf(id))
})
// 一挂上就查：回到搜索页时结果已经在了（上次没取到资料的会话要再试一次）
watch(
  missingConvs,
  (ids) => {
    for (const id of ids) void ensureConversation(id)
  },
  { immediate: true },
)

// 选中的那条：默认选第一条；搜索中保留着，右侧上下文不闪
const selectedKey = ref<string | undefined>(undefined)
const selectedIndex = computed(() => messageRows.value.findIndex((r) => r.key === selectedKey.value))
const selectedRow = computed(() => messageRows.value[selectedIndex.value])
const selectedHit = computed(() => snapshot.value.messages.items[selectedIndex.value])

watch(
  () => [snapshot.value.messages.status, snapshot.value.messages.items] as const,
  ([status, items]) => {
    if (status === 'loading') return
    if (status === 'idle') {
      selectedKey.value = undefined
      return
    }
    if (!items.some((h) => keyOf(h) === selectedKey.value)) selectedKey.value = items[0] ? keyOf(items[0]) : undefined
  },
  { immediate: true },
)

function select(key: string): void {
  selectedKey.value = key
  // 从右侧“其他结果”切过来时，列表里的选中项跟着滚到视野里
  nextTick(() => listEl.value?.querySelector('[aria-selected=true]')?.scrollIntoView({ block: 'nearest' }))
}

/** 列表里的 ↑ ↓ Home End：移动选中项和焦点。 */
function onListKey(e: KeyboardEvent, index: number): void {
  let next = index
  if (e.key === 'ArrowDown') next = index + 1
  else if (e.key === 'ArrowUp') next = index - 1
  else if (e.key === 'Home') next = 0
  else if (e.key === 'End') next = messageRows.value.length - 1
  else return
  e.preventDefault()
  const row = messageRows.value[next]
  if (!row) return
  selectedKey.value = row.key
  listEl.value?.querySelectorAll<HTMLElement>('[role=option]')[next]?.focus()
}

// ---- 右侧上下文：命中消息前后的聊天 ----

const context = shallowRef<ContextMessage[]>([])
const contextLoading = ref(false)
const contextError = ref<string | undefined>(undefined)
let contextToken = 0

const selectedDay = computed(() => (selectedHit.value ? dayLabel(messageTime(selectedHit.value.message), wallNow.value) : ''))

const others = computed<ContextOther[]>(() => {
  const hit = selectedHit.value
  if (!hit) return []
  return messageRows.value
    .filter((r) => r.convId === hit.message.conv_id && r.key !== keyOf(hit))
    .map((r) => ({ key: r.key, parts: r.parts, meta: `${r.sender} · ${r.time}` }))
})

function textOf(m: AnyMessage): string {
  const c = (m.content ?? {}) as Partial<TextContent>
  return m.kind === 'text' ? String(c.text ?? '') : messageSummary(m)
}

/** 撤回事件不单独成行：被撤回的那条原位变成撤回提示（同聊天区的消息流）。 */
function isRecallEvent(m: AnyMessage): boolean {
  return m.sender_kind === 'system' && (m.content as Partial<SystemContent> | undefined)?.event === 'recall'
}

/**
 * 命中前后的聊天。命中那条在整条正文里给关键词加高亮；正文里找不到（服务端按别的方式命中，比如繁简、全半角）时
 * 用服务端给的片段。前后各取几条由 loadMessageContext 决定。
 */
function buildContext(hit: SearchMessageHit, around: StoredMessage[]): ContextMessage[] {
  const msg = hit.message
  const seq = msg.seq
  const nameOf = names.value.nameOf
  const systemCtx = { meId: meId.value, nameOf }
  const toLine = (m: AnyMessage, isHit: boolean): ContextMessage => {
    const time = messageTime(m)
    const day = dayLabel(time, wallNow.value)
    const mine = m.sender_kind === 'user' && m.sender_id === meId.value
    if (m.recalled || m.sender_kind === 'system' || m.kind === 'system') {
      const text = m.recalled ? recallText(m, systemCtx) : systemMessageText((m.content ?? {}) as SystemContent, systemCtx)
      return { key: m.id, day, mine: false, hit: false, name: '', time: formatClock(time), parts: [], system: text }
    }
    const text = textOf(m)
    const marked = markKeyword(text, snapshot.value.keyword)
    const parts = !isHit ? [{ text, hit: false }] : marked.some((p) => p.hit) ? marked : splitHighlight(hit.highlight)
    return {
      key: m.id,
      day,
      mine,
      hit: isHit,
      name: mine ? '我' : senderLabel(m, nameOf),
      userId: m.sender_kind === 'user' ? m.sender_id : undefined,
      time: formatClock(time),
      parts,
    }
  }
  const list = around.filter((m) => !isRecallEvent(m))
  const target = list.find((m) => m.id === msg.id) ?? msg
  return [
    ...list.filter((m) => (m.seq ?? 0) < seq).map((m) => toLine(m, false)),
    toLine(target, true),
    ...list.filter((m) => (m.seq ?? 0) > seq).map((m) => toLine(m, false)),
  ]
}

watch(selectedHit, async (hit) => {
  const token = ++contextToken
  contextError.value = undefined
  if (!hit) {
    context.value = []
    contextLoading.value = false
    return
  }
  contextLoading.value = true
  let around: StoredMessage[] = []
  let failed = false
  try {
    around = await loadMessageContext(hit.message.conv_id, hit.message.seq)
  } catch {
    // 前后的聊天没取到：只显示命中这一条
    failed = true
  }
  if (token !== contextToken) return
  context.value = buildContext(hit, around)
  contextError.value = failed ? '前后的聊天没有取到，可以点“定位到聊天”到会话里看' : undefined
  contextLoading.value = false
})

function locate(): void {
  const hit = selectedHit.value
  if (hit) void locateMessage(hit.message.conv_id, hit.message.seq, hit.message.id)
}

// ---- 文件结果 ----

function fileRow(hit: SearchFileHit, kind: 'chat' | 'space'): FileRowVM {
  void bookTick.value
  void wallNow.value
  const time = Date.parse(kind === 'chat' ? (hit.sent_at ?? '') : (hit.modified_at ?? ''))
  const who =
    kind === 'chat'
      ? hit.sender_id === meId.value
        ? '我'
        : senderLabel({ sender_kind: hit.sender_kind, sender_id: hit.sender_id }, names.value.nameOf)
      : (names.value.nameOf(hit.modified_by ?? 0) ?? '')
  const conv = kind === 'chat' ? conversationOf(hit.conv_id ?? 0) : undefined
  // 单聊的会话名就是对方，不重复写
  const info = [
    kind === 'chat' ? (conv ? conversationTitle(conv) : '会话') : hit.path || '文件库',
    who,
    Number.isNaN(time) ? '' : formatResultTime(time, wallNow.value),
  ]
    .filter(Boolean)
    .filter((part, i, all) => part !== all[i - 1])
    .join(' · ')
  return {
    key: `${kind}:${hit.file.id}:${hit.msg_id ?? hit.entry_id ?? ''}`,
    name: splitHighlight(plainName(hit.name_highlight)),
    badge: fileBadge(hit.file.name, hit.file.mime),
    info,
    meta: [info, formatFileSize(hit.file.size)].filter(Boolean).join(' · '),
    highlights: (hit.content_highlights ?? []).map(splitHighlight),
    hit,
  }
}

function fileSummary(bucket: SearchBucket<unknown>, unit: string): string {
  return `共 ${formatTotal(bucket.total, bucket.totalCapped)} ${unit} · 文件名和文件里的文字都会被搜索`
}

/** 文件页签的两组：聊天文件、文件库文件（会话内搜索没有后者）。 */
const fileGroups = computed<FileGroup[]>(() => {
  const chat: FileGroup = {
    key: 'files',
    label: scoped.value ? '' : '聊天文件',
    rows: snapshot.value.files.items.map((h) => fileRow(h, 'chat')),
    notice: bucketNotice(snapshot.value.files, keyword.value, scoped.value, 'files'),
    summary: fileSummary(snapshot.value.files, '个文件'),
    bucket: snapshot.value.files,
  }
  if (scoped.value) return [chat]
  return [
    chat,
    {
      key: 'spaces',
      label: '文件库文件',
      rows: snapshot.value.spaces.items.map((h) => fileRow(h, 'space')),
      notice: bucketNotice(snapshot.value.spaces, keyword.value, scoped.value, 'spaces'),
      summary: fileSummary(snapshot.value.spaces, '个文件库文件'),
      bucket: snapshot.value.spaces,
    },
  ]
})

// ---- 结果区显示什么 ----

const tabs = computed<Tab[]>(() => (scoped.value ? ['messages', 'files'] : ['messages', 'files', 'people', 'notices']))
// 限定了会话就没有“联系人”“公告”页签：停在那里的换到“消息”
watch(tabs, (list) => {
  if (!list.includes(tab.value)) tab.value = 'messages'
})

const notice = computed<Notice | undefined>(() => {
  if (rangeInvalid.value) return { kind: 'warn', title: '时间范围不对', text: '日期不对，或者起始日期晚于截止日期' }
  const idle = idleNotice(searchKeyword.value, scoped.value, scopedTitle.value, tab.value)
  if (idle) return idle
  if (tab.value === 'messages') return bucketNotice(snapshot.value.messages, keyword.value, scoped.value, 'messages')
  if (tab.value === 'files') return filesNotice(snapshot.value.files, scoped.value ? undefined : snapshot.value.spaces, keyword.value, scoped.value)
  if (tab.value === 'notices') return noticeHitsNotice(snapshot.value.notices, keyword.value, !isConnected(connection.value), !!senderId.value)
  return contacts.value.length + groups.value.length
    ? undefined
    : { kind: 'empty', title: '没有找到联系人', text: `没有姓名、拼音、工号或群名包含“${keyword.value}”的联系人。` }
})
const degraded = computed(() => degradedNotice(snapshot.value.messages))

/** 页签里的 ← →：切到相邻的页签并把焦点带过去。 */
function onTabKey(e: KeyboardEvent): void {
  if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return
  e.preventDefault()
  const list = tabs.value
  const step = e.key === 'ArrowRight' ? 1 : list.length - 1
  const next = list[(list.indexOf(tab.value) + step) % list.length]
  if (!next) return
  tab.value = next
  nextTick(() => tabsEl.value?.querySelectorAll<HTMLElement>('[role=tab]')[list.indexOf(next)]?.focus())
}

function moreLabel(bucket: SearchBucket<unknown>): string {
  return bucket.loadingMore ? '正在加载…' : bucket.moreError ? '没有取到更多结果，再试一次' : '加载更多'
}

/** 联系人行的第二行：部门 · 职务；都没有时显示工号。 */
function contactLine(c: OrgContact): string {
  const membership = primaryMembership(c)
  void bookTick.value
  const parts = [membership ? book.dept(membership.dept_id)?.name : undefined, membership?.title].filter(Boolean)
  return parts.join(' · ') || c.username || ''
}

/** 群行的第二行：人数；已退出、被移出、已解散的写明现状。 */
function groupLine(g: StoredConversation): string {
  return isConvActive(g) ? `${g.member_count ?? 0} 人 · 群聊` : readonlyText(g.readonly_reason) || '群聊'
}

/** 文件库文件打开它所在的文件夹并选中；聊天文件跳到那条消息。 */
function openHit(hit: SearchFileHit): void {
  if (hit.space_id && hit.entry_id) openFiles({ at: 'entry', spaceId: hit.space_id, entryId: hit.entry_id })
  else if (hit.conv_id && hit.msg_id) void locateMessage(hit.conv_id, hit.seq, hit.msg_id)
}

function download(file: FileRef): void {
  void downloadFile({ id: file.id, name: file.name ?? '文件', size: file.size ?? 0 })
}

function onEsc(): void {
  if (searchKeyword.value) searchKeyword.value = ''
  else emit('close')
}

function clearKeyword(): void {
  searchKeyword.value = ''
  inputEl.value?.focus()
}
</script>

<template>
  <main
    class="pane srp"
    aria-label="搜索聊天记录"
  >
    <header class="pnh sqh">
      <label
        class="ipt ipw sqi"
        :class="{ 'is-err': keywordProblem(keyword) === 'too-long' }"
      >
        <ImIcon
          name="search"
          :size="16"
        />
        <span class="sr">搜索关键词</span>
        <input
          ref="inputEl"
          v-model="searchKeyword"
          type="text"
          placeholder="搜索联系人、群聊、聊天记录和文件"
          autocomplete="off"
          enterkeyhint="search"
          @keydown.esc="onEsc"
          @keydown.enter="onEnter"
        >
        <button
          v-if="searchKeyword"
          type="button"
          class="ib sm"
          aria-label="清空关键词"
          @click="clearKeyword"
        >
          <ImIcon
            name="close"
            :size="16"
          />
        </button>
      </label>
      <button
        type="button"
        class="btn btn-g"
        @click="emit('close')"
      >
        取消
      </button>
    </header>

    <div class="sqf">
      <div class="flt">
        <span>会话</span>
        <FilterPick
          :model-value="searchConvId || undefined"
          label="会话"
          all-text="全部会话"
          :selected-text="scoped ? scopedTitle : undefined"
          :source="convSource"
          :searchable="convSearchable"
          search-placeholder="搜索会话"
          @update:model-value="searchConvId = $event ?? 0"
        />
      </div>
      <div class="flt">
        <span>发送人</span>
        <FilterPick
          v-model="senderId"
          label="发送人"
          all-text="全部"
          :source="senderSource"
          :searchable="senderSearchable"
          search-placeholder="输入姓名、拼音或工号"
          empty-hint="输入姓名、拼音或工号查找"
        />
      </div>
      <label class="flt">
        <span>时间</span>
        <span class="sel">
          <select
            v-model="timePreset"
            class="ipt ipt-sm"
            aria-label="时间"
          >
            <option value="30d">
              最近 30 天
            </option>
            <option value="7d">
              最近 7 天
            </option>
            <option value="today">
              今天
            </option>
            <option value="custom">
              自定义…
            </option>
          </select>
          <ImIcon
            name="chevron-down"
            :size="16"
          />
        </span>
      </label>
      <span
        v-if="timePreset === 'custom'"
        class="sqr"
      >
        <DateBox
          v-model="customFrom"
          label="起始日期"
          :max="customTo"
        />
        <span>至</span>
        <DateBox
          v-model="customTo"
          label="截止日期"
          :min="customFrom"
        />
        <span
          v-if="customHint"
          class="help sq-dh"
          :class="{ errt: rangeInvalid }"
        >{{ customHint }}</span>
      </span>
      <span class="fill" />
      <span
        class="sqn"
        :title="rangeNote"
      >
        <ImIcon
          name="info"
          :size="14"
        />
        {{ rangeNote }}
      </span>
    </div>

    <nav
      ref="tabsEl"
      class="tabs sqt"
      role="tablist"
      aria-label="结果类型"
      @keydown="onTabKey"
    >
      <button
        :id="tabId('messages')"
        type="button"
        role="tab"
        :aria-selected="tab === 'messages'"
        :tabindex="tab === 'messages' ? 0 : -1"
        :aria-controls="panelId"
        @click="tab = 'messages'"
      >
        消息<span
          v-if="messagesCount"
          class="bdg mt num"
        >{{ messagesCount }}</span>
      </button>
      <button
        :id="tabId('files')"
        type="button"
        role="tab"
        :aria-selected="tab === 'files'"
        :tabindex="tab === 'files' ? 0 : -1"
        :aria-controls="panelId"
        @click="tab = 'files'"
      >
        文件<span
          v-if="filesCount"
          class="bdg mt num"
        >{{ filesCount }}</span>
      </button>
      <button
        v-if="!scoped"
        :id="tabId('people')"
        type="button"
        role="tab"
        :aria-selected="tab === 'people'"
        :tabindex="tab === 'people' ? 0 : -1"
        :aria-controls="panelId"
        @click="tab = 'people'"
      >
        联系人<span
          v-if="peopleCount"
          class="bdg mt num"
        >{{ peopleCount }}</span>
      </button>
      <button
        v-if="!scoped"
        :id="tabId('notices')"
        type="button"
        role="tab"
        :aria-selected="tab === 'notices'"
        :tabindex="tab === 'notices' ? 0 : -1"
        :aria-controls="panelId"
        @click="tab = 'notices'"
      >
        公告<span
          v-if="noticesCount"
          class="bdg mt num"
        >{{ noticesCount }}</span>
      </button>
    </nav>

    <div
      :id="panelId"
      class="sqb"
      role="tabpanel"
      :aria-labelledby="tabId(tab)"
    >
      <!-- 消息 -->
      <template v-if="tab === 'messages'">
        <SearchNotice
          v-if="notice"
          :notice="notice"
          @retry="run"
        />
        <template v-else>
          <SearchNotice
            v-if="degraded"
            :notice="degraded"
          />
          <div
            ref="listEl"
            class="rl"
            role="listbox"
            aria-label="消息结果"
          >
            <button
              v-for="(row, i) in messageRows"
              :key="row.key"
              type="button"
              class="ci rr"
              role="option"
              :aria-selected="row.key === selectedKey"
              :tabindex="row.key === selectedKey ? 0 : -1"
              @click="select(row.key)"
              @keydown="onListKey($event, i)"
            >
              <ImFace
                :name="row.faceName"
                :shape="row.faceShape"
                :size="40"
                :user="row.userId !== undefined ? { id: row.userId, avatar_ver: avatarOf(row.userId) } : undefined"
              />
              <span class="cb">
                <span class="cr">
                  <span class="cnw">
                    <span class="cn ell">{{ row.title }}</span>
                    <span class="rw">{{ row.sender }}</span>
                  </span>
                  <span class="ctm num">{{ row.time }}</span>
                </span>
                <span class="cp ell num"><HighlightText :parts="row.parts" /></span>
              </span>
            </button>
          </div>
          <p class="sqe">
            共 {{ messagesCount }} 条消息 · 按时间从近到远 · 点一条在右侧看前后的聊天
          </p>
          <button
            v-if="snapshot.messages.nextCursor"
            type="button"
            class="btn btn-sm sq-more"
            :disabled="snapshot.messages.loadingMore"
            @click="searcher.loadMore('messages')"
          >
            {{ moreLabel(snapshot.messages) }}
          </button>
        </template>
      </template>

      <!-- 文件：聊天文件、文件库文件两组 -->
      <template v-else-if="tab === 'files'">
        <SearchNotice
          v-if="notice"
          :notice="notice"
          icon="files"
          @retry="run"
        />
        <template v-else>
          <template
            v-for="group in fileGroups"
            :key="group.key"
          >
            <h3
              v-if="group.label"
              class="lb sq-gl"
            >
              {{ group.label }}
            </h3>
            <template v-if="group.rows.length">
              <div
                class="rl"
                role="list"
                :aria-label="group.label || '聊天文件'"
              >
                <div
                  v-for="row in group.rows"
                  :key="row.key"
                  class="ci rr rf"
                  role="listitem"
                >
                  <span
                    class="fi"
                    :class="row.badge.cls || 'sq-fi'"
                  >{{ row.badge.label }}</span>
                  <span class="cb">
                    <span class="cn ell"><HighlightText :parts="row.name" /></span>
                    <span class="cp ell num">{{ row.meta }}</span>
                    <span
                      v-for="(text, i) in row.highlights"
                      :key="i"
                      class="cp ell sq-fh"
                    >
                      <span class="sq-fl">正文</span><HighlightText :parts="text" />
                    </span>
                  </span>
                  <span class="fa">
                    <button
                      v-if="previewKind(row.hit.file.name ?? '') !== 'none'"
                      type="button"
                      class="btn btn-sm"
                      @click="openPreview({ file: row.hit.file, info: row.info, library: !!row.hit.space_id })"
                    >
                      预览
                    </button>
                    <button
                      type="button"
                      class="btn btn-sm"
                      @click="openHit(row.hit)"
                    >
                      {{ group.key === 'spaces' ? '打开位置' : '定位' }}
                    </button>
                    <button
                      type="button"
                      class="btn btn-sm"
                      @click="download(row.hit.file)"
                    >
                      下载
                    </button>
                  </span>
                </div>
              </div>
              <p class="sqe">
                {{ group.summary }}
              </p>
              <button
                v-if="group.bucket.nextCursor"
                type="button"
                class="btn btn-sm sq-more"
                :disabled="group.bucket.loadingMore"
                @click="searcher.loadMore(group.key)"
              >
                {{ moreLabel(group.bucket) }}
              </button>
            </template>
            <SearchNotice
              v-else-if="group.notice && group.notice.kind !== 'empty'"
              :notice="group.notice"
              icon="files"
              @retry="run"
            />
            <p
              v-else
              class="sqe"
            >
              {{ group.notice?.title }}
            </p>
          </template>
        </template>
      </template>

      <!-- 公告 -->
      <template v-else-if="tab === 'notices'">
        <SearchNotice
          v-if="notice"
          :notice="notice"
          icon="notice-horn"
          @retry="run"
        />
        <template v-else>
          <NoticeHits
            :hits="snapshot.notices.items"
            :now="wallNow"
          />
          <p class="sqe">
            共 {{ noticesCount }} 条公告 · 按发布时间从近到远 · 点一条看全文
          </p>
          <button
            v-if="snapshot.notices.nextCursor"
            type="button"
            class="btn btn-sm sq-more"
            :disabled="snapshot.notices.loadingMore"
            @click="searcher.loadMore('notices')"
          >
            {{ moreLabel(snapshot.notices) }}
          </button>
        </template>
      </template>

      <!-- 联系人、群：不经服务端 -->
      <template v-else>
        <SearchNotice
          v-if="notice"
          :notice="notice"
          icon="contacts"
          @retry="run"
        />
        <template v-else>
          <div
            v-if="contacts.length"
            class="rl"
            role="list"
            aria-label="联系人"
          >
            <div
              v-for="c in contacts"
              :key="c.id"
              class="ci rr"
              role="listitem"
            >
              <button
                type="button"
                class="ci-main"
                @click="openDirect(c.id)"
              >
                <ImFace
                  :name="c.display_name"
                  :size="40"
                  :user="{ id: c.id, avatar_ver: avatarOf(c.id) }"
                />
                <span class="cb">
                  <span class="cr">
                    <span class="cnw">
                      <span class="cn ell">{{ c.display_name }}</span>
                    </span>
                  </span>
                  <span class="cr"><span class="cp ell">{{ contactLine(c) }}</span></span>
                </span>
                <span class="lk">{{ c.id === meId ? SELF_CONV_TITLE : '发消息' }}</span>
              </button>
            </div>
          </div>
          <div
            v-if="groups.length"
            class="rl"
            role="list"
            aria-label="群聊"
          >
            <div
              v-for="g in groups"
              :key="g.id"
              class="ci rr"
              role="listitem"
            >
              <button
                type="button"
                class="ci-main"
                @click="openConversation(g.id)"
              >
                <ImFace
                  :name="conversationTitle(g)"
                  shape="square"
                  :size="40"
                />
                <span class="cb">
                  <span class="cr">
                    <span class="cnw"><span class="cn ell">{{ conversationTitle(g) }}</span></span>
                  </span>
                  <span class="cr"><span class="cp ell">{{ groupLine(g) }}</span></span>
                </span>
                <span class="lk">打开</span>
              </button>
            </div>
          </div>
        </template>
      </template>
    </div>
  </main>

  <SearchContext
    v-if="tab === 'messages' && !notice && selectedHit && selectedRow"
    :title="selectedRow.title"
    :day="selectedDay"
    :messages="context"
    :loading="contextLoading"
    :error="contextError"
    :others="others"
    :avatar-of="avatarOf"
    @locate="locate"
    @pick="select"
  />
</template>

<style scoped>
/* 头部 = 关键词输入框（聚焦态）+ 取消 */
.sqh {
  gap: 12px;
  padding-right: 20px;
}
.sqi {
  flex: 1;
  min-width: 0;
  height: var(--h-lg);
  font-size: 15px;
}
.sqi > svg {
  flex: none;
  color: var(--ink2);
}
.sqi .ib {
  margin-right: -8px;
  color: var(--ink3);
}
.sqh .btn-g {
  flex: none;
}

/* 筛选：标签 + 下拉，右侧一句范围说明 */
.sqf {
  flex: none;
  padding: 16px 24px 4px;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 16px;
}
.flt,
.flt > span:first-child {
  white-space: nowrap;
}
.flt {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink2);
}
.flt .sel select {
  width: auto;
  min-width: 120px;
}
/* 两个日期和它们的说明在一起，放不下时整个换行 */
.sqr {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
  white-space: nowrap;
}
.sq-dh.errt {
  display: inline;
}
/* 空间不够时（选了自定义时间、窗口窄）这句说明换到下一行 */
.fill {
  flex: 1 0 0;
}
.sqn {
  max-width: 100%;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.sqn svg {
  flex: none;
}
.sqt {
  flex: none;
  margin: 0 24px;
}
.sqt .bdg {
  margin-left: 2px;
}

/* 结果列表：会话行的样子（头像 40、68 高）；选中 = 浮起卡片 + 3px 蓝条 */
.sqb {
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding: 12px 16px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}
/* 列表的行自己有 8px 内边距；提示条没有，补上才和标题、页签对齐 */
.sqb > .note {
  margin: 0 8px;
}
.rl {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.ci {
  position: relative;
  width: 100%;
  flex: none;
  display: flex;
  gap: 12px;
  align-items: center;
  padding: 0 12px;
  border: 1px solid transparent;
  border-radius: var(--r-card);
  background: none;
  text-align: left;
  color: var(--ink);
  font-size: 14px;
  line-height: 22px;
}
.rr {
  height: 68px;
}
.rr:hover {
  background: var(--row-hv);
}
.rr[aria-selected='true'] {
  background: var(--sel);
  border-color: var(--sel-ln);
  box-shadow: var(--sel-sh);
}
.rr[aria-selected='true']::before {
  content: '';
  position: absolute;
  left: -1px;
  top: 20px;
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
  padding: 0;
  border: 0;
  background: none;
  text-align: left;
  color: inherit;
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
.ctm {
  flex: none;
  display: flex;
  align-items: center;
  gap: 4px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.cp {
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
}
.rr .cp {
  color: var(--ink2);
}
.rw {
  flex: none;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
}
/* 文件行：不可选中（操作在右侧按钮上）；带正文命中片段时行高随内容 */
.rf {
  height: auto;
  min-height: 68px;
  padding-top: 8px;
  padding-bottom: 8px;
  cursor: default;
}
.rf .cb {
  gap: 0;
}
.rf .cn {
  font-size: 14px;
}
.rf .fa {
  flex: none;
  display: flex;
  gap: 8px;
}
.sq-fi {
  background: var(--gs);
  color: var(--ink2);
}
.sq-fh {
  padding-left: 8px;
  border-left: 2px solid var(--hl);
  color: var(--ink3);
}
.sq-fl {
  margin-right: 4px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.sq-gl {
  padding: 4px 12px 0;
}
.sqe {
  margin: 0;
  padding: 0 12px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.sq-more {
  align-self: center;
}
</style>
