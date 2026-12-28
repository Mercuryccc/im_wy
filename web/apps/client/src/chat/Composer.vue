<script setup lang="ts">
/**
 * 输入区（原型 ModeLight 的 .cmp / .cbox + ChatActions 的引用条）：
 * - 文字消息，最多 5000 字（messages.md）；表情是 Unicode 字符，由表情面板插入；
 * - 表情面板的“收藏”页：点收藏的表情直接发出（sticker 消息），添加、删除、排序交给聊天区（chat/EmojiPanel.vue）；
 * - 群里输入 @ 弹出成员选择，选中后插入“@姓名 ”并记下被 @ 的人（以 mentions 为准，messages.md）；
 *   “所有人”只有群主和群管理员能选；AI 助手不是群成员，用得了时排在最后，用不了时写明原因；
 * - 引用回复：消息菜单里点“引用回复”后显示引用条，发送时带上；
 * - 没发的草稿按会话存着（chat/drafts.ts）：聊天区给每个会话一个新的输入区，不会带到别的会话去；
 * - 发送方式在个人设置里切换：Enter 发送（Shift + Enter 换行）或 Ctrl + Enter 发送（Enter 换行）；
 *   输入法组字过程中的回车不发送；
 * - 发送文件：点“发送文件”选文件（可多选）；粘贴截图或文件时先确认（剪贴板里有文字时照常粘贴文字）；
 *   拖放由聊天区处理。传输列表展开时“发送文件”按下，旁边提示可以拖放和单个文件的上限（原型 FileTransfer）。
 *   桌面端（nativePick）不用网页的选文件框，交给聊天区打开系统对话框，拿到本机路径（重启后能接着传）。
 * - AI 写作：点按钮或按 Ctrl + J 打开，面板由聊天区经 writing 插槽给出；面板点了“替换”“插入”才改输入框里的文字。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { AI_NAME, TEXT_MAX } from '@im/core'
import type { ConvMember, Sticker, TextContent } from '@im/protocol'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import ImPop from '../components/ImPop.vue'
import type { TextSpan } from '../ai/writing'
import { useDraft } from './drafts'
import EmojiPanel from './EmojiPanel.vue'
import type { MessageVM } from './rows'

const MAX_HEIGHT = 176

interface Candidate {
  key: string
  userId?: number
  name: string
  all?: boolean
  ai?: boolean
}

const props = defineProps<{
  /** 草稿属于哪个会话；换会话时换一个新的输入区，不要只改这个。 */
  convId: number
  /** 可以 @ 的成员（群聊）；单聊、应用会话为空。 */
  members: ConvMember[]
  nameOf: (id: number) => string | undefined
  avatarOf: (userId: number) => number | undefined
  /** 群主和群管理员可以 @所有人。 */
  canMentionAll: boolean
  /** 群里能不能 @AI 助手：还不知道时没有，problem 是用不了的原因；mayUsePublic：内容可能发给第三方公网模型。 */
  ai?: { problem?: string; mayUsePublic?: boolean }
  /** 引用回复的消息；没有引用时为 null。 */
  quote: MessageVM | null
  sendKey: 'enter' | 'ctrl-enter'
  /** 传输列表展开：“发送文件”显示为按下，旁边显示拖放提示。 */
  filesOn?: boolean
  /** 桌面端：“发送文件”改为发出 pickNative，由聊天区打开系统的选择文件对话框。 */
  nativePick?: boolean
  /** 单个文件的上限，如“4 GB”。 */
  maxFileText?: string
  /** 收藏表情（表情面板的“收藏”页）；不给时按还没取到显示。 */
  stickers?: { items: Sticker[]; loaded: boolean; failed: boolean; adding: number }
  /** AI 写作：还不知道能不能用时没有，problem 是用不了的原因。 */
  writing?: { problem?: string }
  /** 服务器不可达：direct 时发出的走直连，否则等恢复后发出。 */
  offline?: 'direct' | 'queue'
}>()

const emit = defineEmits<{
  send: [text: string, opts: { mentions: number[]; mentionAll: boolean; mentionAi: boolean }]
  cancelQuote: []
  /** 选好的文件。 */
  files: [files: File[]]
  /** 粘贴的截图或文件：由聊天区确认后再发。 */
  pasteFiles: [files: File[]]
  /** 桌面端点了“发送文件”。 */
  pickNative: []
  /** 点了“截图”：桌面端由聊天区开始截图。 */
  capture: []
  /** 点了“聊天记录”。 */
  history: []
  /** 收藏表情：发出、从本机添加、删除、挪位置、切到“收藏”页时取列表。 */
  sendSticker: [sticker: Sticker]
  addSticker: [file: File]
  deleteSticker: [id: number]
  moveSticker: [id: number, to: number]
  needStickers: []
}>()

const ta = ref<HTMLTextAreaElement>()
const picker$ = ref<HTMLInputElement>()
const { draft, save: saveDraft } = useDraft(props.convId)
const text = ref(draft?.text ?? '')
const mentions = ref<number[]>(draft?.mentions ?? [])
const mentionAll = ref(!!draft?.mentionAll)
const mentionAi = ref(!!draft?.mentionAi)
const emojiOpen = ref(false)
/** 表情面板上次停在哪一页，下次打开还在那一页。 */
const emojiTab = ref<'emoji' | 'sticker'>('emoji')
/** 正在输入的 @：起点、已输入的部分、高亮的候选项。 */
const picker = ref<{ start: number; query: string; index: number } | null>(null)
const caretLeft = ref(16)

defineSlots<{ writing(p: { keyboard: boolean; selected?: TextSpan; draft: string; apply: typeof applyWriting; close: () => void }): unknown }>()

/** 打开着的 AI 写作；selected 是最近选中的文字。 */
const writingOn = ref<{ selected?: TextSpan; keyboard: boolean }>()

const canSend = computed(() => !!text.value.trim())
const placeholder = computed(() =>
  props.offline
    ? props.offline === 'direct' ? '直连发送中，对方在线即时送达' : '服务器连接中断，发出的消息会在恢复后送达'
    : (props.sendKey === 'enter' ? '输入消息，Enter 发送，Shift + Enter 换行' : '输入消息，Ctrl + Enter 发送，Enter 换行') +
      (props.members.length ? '，@ 提及成员' : ''),
)

const candidates = computed<Candidate[]>(() => candidatesFor(picker.value?.query ?? ''))

/** 名字里含有已输入部分的成员；“所有人”排在最前（只有群主和群管理员能选）。 */
function candidatesFor(query: string): Candidate[] {
  const q = query.toLowerCase()
  const list: Candidate[] = props.members
    .filter((m) => !m.disabled && m.user.display_name.toLowerCase().includes(q))
    .map((m) => ({ key: `u${m.user.id}`, userId: m.user.id, name: m.user.display_name }))
  if (props.canMentionAll && '所有人'.includes(q)) list.unshift({ key: 'all', name: '所有人', all: true })
  const shown = list.slice(0, 50)
  if (props.ai && !props.ai.problem && AI_NAME.toLowerCase().includes(q)) shown.push({ key: 'ai', name: AI_NAME, ai: true })
  return shown
}

function autoGrow(): void {
  const el = ta.value
  if (!el) return
  el.style.height = 'auto'
  el.style.height = `${Math.min(el.scrollHeight, MAX_HEIGHT)}px`
}

/** 量出光标在输入框里的横向位置（用同字体、同宽度的影子元素），@ 面板贴着光标弹出。 */
function measureCaretX(upTo: number): number {
  const el = ta.value
  if (!el) return 16
  const mirror = document.createElement('div')
  mirror.setAttribute('aria-hidden', 'true')
  const style = getComputedStyle(el)
  mirror.style.cssText = `position:absolute;top:0;left:-9999px;visibility:hidden;white-space:pre-wrap;overflow-wrap:anywhere;width:${el.clientWidth}px;font:${style.font};letter-spacing:${style.letterSpacing};padding:${style.padding};border:0;`
  mirror.textContent = text.value.slice(0, upTo)
  const mark = document.createElement('span')
  mark.textContent = '|'
  mirror.appendChild(mark)
  document.body.appendChild(mirror)
  const x = Math.min(mark.offsetLeft, el.clientWidth - 120)
  mirror.remove()
  return 16 + Math.max(0, x)
}

function detectAt(): void {
  const el = ta.value
  if (!el || !props.members.length) {
    picker.value = null
    return
  }
  const caret = el.selectionStart
  const before = text.value.slice(0, caret)
  const at = before.lastIndexOf('@')
  // “@”要在行首或空格之后，“@”和光标之间只有名字的一部分
  if (at < 0 || (at > 0 && !/\s/.test(before[at - 1]!))) {
    picker.value = null
    return
  }
  const query = before.slice(at + 1)
  if (/[\r\n]/.test(query) || query.length > 20) {
    picker.value = null
    return
  }
  if (!candidatesFor(query).length) {
    picker.value = null
    return
  }
  const index = Math.min(picker.value?.index ?? 0, candidatesFor(query).length - 1)
  picker.value = { start: at, query, index }
  caretLeft.value = measureCaretX(at)
}

/** 正文里已经没有“@姓名”的，从被 @ 的人里去掉。 */
function syncMentions(): void {
  const body = text.value
  mentions.value = mentions.value.filter((id) => body.includes(`@${props.nameOf(id) ?? ''}`))
  if (mentionAll.value && !body.includes('@所有人')) mentionAll.value = false
  if (mentionAi.value && !body.includes(`@${AI_NAME}`)) mentionAi.value = false
}

/** 那段文字现在在哪；改过了、同样的文字不止一处分不清是哪一处时返回 -1。 */
function locate(span: TextSpan): number {
  if (span.all) return text.value === span.text ? 0 : -1
  if (text.value.startsWith((span.before ?? '') + span.text)) return span.start
  if (span.many) return -1 // 只剩一处的，也可能是另一处
  const at = text.value.indexOf(span.text)
  return at === text.value.lastIndexOf(span.text) ? at : -1
}

/** 记下选中的文字，首尾的空白和换行不算：替换后还留在原处。点到别处、选区空了时留着原来的；那段文字改掉了就没有了。 */
function onSelect(): void {
  const el = ta.value
  const on = writingOn.value
  if (!el || !on) return
  const picked = text.value.slice(el.selectionStart, el.selectionEnd)
  const lead = picked.length - picked.trimStart().length
  const [start, body] = [el.selectionStart + lead, picked.trim()]
  const many = text.value.indexOf(body) !== text.value.lastIndexOf(body)
  if (body) on.selected = { start, text: body, before: text.value.slice(0, start), many }
  else if (on.selected && locate(on.selected) < 0) on.selected = undefined
}

function toggleWriting(keyboard: boolean): void {
  if (writingOn.value) return closeWriting()
  if (!props.writing || props.writing.problem) return
  picker.value = null
  writingOn.value = { keyboard }
  onSelect()
}

function closeWriting(): void {
  if (!writingOn.value) return
  writingOn.value = undefined
  ta.value?.focus()
}

/** 把写作结果放进输入框：替换那段文字，或插在它后面（没有就插在最后）。放不进去时返回原因。 */
function applyWriting(mode: 'replace' | 'insert', result: string, target?: TextSpan): string | undefined {
  const at = target ? locate(target) : -1
  if (mode === 'replace' && at < 0) return '原来的文字已经改过，不能替换；可以点“插入”'
  const end = at < 0 ? text.value.length : at + target!.text.length
  const before = text.value.slice(0, mode === 'replace' ? at : end)
  const head = before + (mode === 'insert' && before && !/\s$/.test(before) ? ' ' : '') + result
  const next = head + text.value.slice(end)
  if (next.length > TEXT_MAX) return `放进去会超过 ${TEXT_MAX} 字，请先删掉一些`
  text.value = next
  syncMentions()
  closeWriting()
  nextTick(() => {
    ta.value?.setSelectionRange(head.length, head.length)
    autoGrow()
  })
}

function onInput(): void {
  syncMentions()
  onSelect()
  autoGrow()
  detectAt()
}

function pick(c: Candidate): void {
  const el = ta.value
  const p = picker.value
  if (!el || !p) return
  const caret = el.selectionStart
  const insert = c.all ? '@所有人 ' : `@${c.name} `
  text.value = text.value.slice(0, p.start) + insert + text.value.slice(caret)
  if (c.all) mentionAll.value = true
  else if (c.ai) mentionAi.value = true
  else if (c.userId !== undefined) mentions.value = [...new Set([...mentions.value, c.userId])]
  picker.value = null
  nextTick(() => {
    el.focus()
    const pos = p.start + insert.length
    el.setSelectionRange(pos, pos)
    autoGrow()
  })
}

function move(delta: number): void {
  const p = picker.value
  if (!p) return
  const n = candidates.value.length
  p.index = (p.index + delta + n) % n
}

function insertEmoji(emoji: string): void {
  const el = ta.value
  if (!el) return
  const start = el.selectionStart
  const end = el.selectionEnd
  text.value = text.value.slice(0, start) + emoji + text.value.slice(end)
  emojiOpen.value = false
  nextTick(() => {
    el.focus()
    const pos = start + emoji.length
    el.setSelectionRange(pos, pos)
    autoGrow()
  })
}

function sendSticker(s: Sticker): void {
  emojiOpen.value = false
  emit('sendSticker', s)
  nextTick(() => ta.value?.focus())
}

function onKeydown(e: KeyboardEvent): void {
  // 输入法正在组字：回车是确认候选词，不处理
  if (e.isComposing || e.keyCode === 229) return
  if ((e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey && e.key.toLowerCase() === 'j') {
    e.preventDefault()
    toggleWriting(true)
    return
  }
  if (picker.value) {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      move(e.key === 'ArrowDown' ? 1 : -1)
      return
    }
    if (e.key === 'Enter' || e.key === 'Tab') {
      e.preventDefault()
      const hit = candidates.value[picker.value.index]
      if (hit) pick(hit)
      return
    }
    if (e.key === 'Escape') {
      e.preventDefault()
      picker.value = null
      return
    }
  }
  if (e.key === 'Escape' && writingOn.value) {
    e.preventDefault()
    closeWriting()
    return
  }
  const enter = e.key === 'Enter' && !e.shiftKey
  const shouldSend = props.sendKey === 'enter' ? enter && !e.ctrlKey && !e.metaKey && !e.altKey : enter && (e.ctrlKey || e.metaKey)
  if (shouldSend) {
    e.preventDefault()
    send()
  }
}

/** 还在群里、能 @ 的人；名单还没取到时不知道，先当成在。 */
function here(id: number): boolean {
  return !props.members.length || props.members.some((m) => m.user.id === id && !m.disabled)
}

function send(): void {
  const body = text.value.trim()
  if (!body) return
  // 写到一半有人退群、本人不再是群管理员：带着原来的 @ 服务端会拒绝
  emit('send', body, { mentions: mentions.value.filter(here), mentionAll: mentionAll.value && props.canMentionAll, mentionAi: mentionAi.value && !!props.ai })
  text.value = ''
  mentions.value = []
  mentionAll.value = mentionAi.value = false
  picker.value = null
  writingOn.value = undefined
  nextTick(autoGrow)
}

/** 撤回后重新编辑：连同里面的 @ 放回来；正在写的留着，接在它后面。放不下时返回原因。 */
function reedit(content: TextContent): string | undefined {
  const now = text.value.trimEnd()
  const already = now === content.text || now.endsWith('\n' + content.text) // 上次点的还原样在里面：不再接一遍
  const own = text.value.trim() ? text.value.replace(/\n?$/, '\n') : ''
  const next = already ? text.value : own + content.text
  if (next.length > TEXT_MAX) return `放进输入框会超过 ${TEXT_MAX} 字，请先发出或删掉正在写的内容`
  text.value = next
  mentions.value = [...new Set([...mentions.value, ...(content.mentions ?? []).filter(here)])]
  if (content.mention_all && props.canMentionAll) mentionAll.value = true
  syncMentions()
  // 里面的“@AI 助手”照样算提问
  if (props.ai && !props.ai.problem && content.text.includes(`@${AI_NAME}`)) mentionAi.value = true
  nextTick(() => {
    autoGrow()
    ta.value?.focus()
    ta.value?.setSelectionRange(next.length, next.length)
  })
}

/** 点“@”按钮：在光标处插入“@”并弹出成员选择。 */
function typeAt(): void {
  const el = ta.value
  if (!el) return
  const start = el.selectionStart
  const needsSpace = start > 0 && !/\s/.test(text.value[start - 1]!)
  text.value = text.value.slice(0, start) + (needsSpace ? ' @' : '@') + text.value.slice(start)
  nextTick(() => {
    const pos = start + (needsSpace ? 2 : 1)
    el.focus()
    el.setSelectionRange(pos, pos)
    detectAt()
  })
}

function pickFiles(): void {
  if (props.nativePick) emit('pickNative')
  else picker$.value?.click()
}

function onPicked(e: Event): void {
  const input = e.target as HTMLInputElement
  const files = Array.from(input.files ?? [])
  input.value = '' // 同一个文件可以再选一次
  if (files.length) emit('files', files)
}

/** 粘贴：剪贴板里有文字就照常粘贴文字（比如从表格里复制的内容同时带图片），只有文件时交给聊天区确认。 */
function onPaste(e: ClipboardEvent): void {
  const data = e.clipboardData
  if (!data) return
  const files = Array.from(data.files ?? [])
  if (!files.length || data.getData('text/plain')) return
  e.preventDefault()
  emit('pasteFiles', files)
}

function onDocumentPointer(e: PointerEvent): void {
  if (picker.value && !(e.composedPath() as Node[]).some((n) => n instanceof HTMLElement && (n.classList.contains('at-panel') || n === ta.value))) {
    picker.value = null
  }
}

onMounted(() => {
  document.addEventListener('pointerdown', onDocumentPointer, true)
  autoGrow()
})

onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onDocumentPointer, true)
  saveDraft({ text: text.value, mentions: [...mentions.value], mentionAll: mentionAll.value, mentionAi: mentionAi.value })
})

defineExpose({ reedit, focus: () => ta.value?.focus(), pickFiles, closeWriting })
</script>

<template>
  <div class="cmp">
    <slot
      v-if="writingOn"
      name="writing"
      :selected="writingOn.selected"
      :keyboard="writingOn.keyboard"
      :draft="text"
      :apply="applyWriting"
      :close="closeWriting"
    />
    <div class="cbox">
      <div
        v-if="quote"
        class="qbar"
      >
        <ImIcon
          name="reply"
          :size="16"
        />
        <span class="ell"><b>回复 {{ quote.senderName }}：</b>{{ quote.text.length > 60 ? `${quote.text.slice(0, 60)}…` : quote.text }}</span>
        <button
          type="button"
          class="ib sm"
          aria-label="取消引用"
          @click="emit('cancelQuote')"
        >
          <ImIcon
            name="close"
            :size="16"
          />
        </button>
      </div>
      <label
        class="sr"
        for="composer"
      >输入消息</label>
      <textarea
        id="composer"
        ref="ta"
        v-model="text"
        rows="1"
        :placeholder="placeholder"
        :maxlength="TEXT_MAX"
        autocomplete="off"
        @input="onInput"
        @keydown="onKeydown"
        @click="detectAt(); onSelect()"
        @select="onSelect"
        @blur="syncMentions"
        @paste="onPaste"
      />
      <input
        ref="picker$"
        type="file"
        multiple
        hidden
        aria-hidden="true"
        tabindex="-1"
        @change="onPicked"
      >

      <p
        v-if="mentionAi && ai?.mayUsePublic"
        class="help ai-pub"
        role="status"
      >
        @AI 助手的内容会脱敏后发给第三方模型
      </p>

      <div
        v-if="picker"
        class="menu at-panel"
        role="listbox"
        aria-label="选择要 @ 的人"
        :style="{ left: `${caretLeft}px` }"
      >
        <button
          v-for="(c, i) in candidates"
          :key="c.key"
          type="button"
          role="option"
          :aria-selected="i === picker.index"
          :class="{ hv: i === picker.index }"
          @mousedown.prevent
          @click="pick(c)"
        >
          <template v-if="c.all">
            <ImIcon
              name="notice-horn"
              :size="16"
            />所有人
            <span class="at-all">群主和群管理员可用</span>
          </template>
          <template v-else-if="c.ai">
            <span class="at-ai"><ImIcon
              name="spark"
              :size="14"
            /></span>{{ c.name }}
            <span class="at-all">{{ ai?.mayUsePublic ? '内容会脱敏后发给第三方模型' : '向 AI 提问' }}</span>
          </template>
          <template v-else>
            <ImFace
              :name="c.name"
              :size="20"
              :user="{ id: c.userId ?? 0, avatar_ver: avatarOf(c.userId ?? 0) }"
            />
            {{ c.name }}
          </template>
        </button>
        <p
          v-if="ai?.problem && !picker.query"
          class="at-off"
        >
          <span class="at-ai"><ImIcon
            name="spark"
            :size="14"
          /></span>{{ AI_NAME }}<span class="at-all">{{ ai.problem }}</span>
        </p>
      </div>

      <div class="tools">
        <ImPop
          :open="emojiOpen"
          placement="top-start"
          label="表情"
          @close="emojiOpen = false"
        >
          <template #trigger>
            <button
              type="button"
              class="ib"
              aria-label="表情"
              aria-haspopup="dialog"
              :aria-expanded="emojiOpen"
              @click="emojiOpen = !emojiOpen"
            >
              <ImIcon
                name="emoji"
                :size="20"
              />
            </button>
          </template>
          <EmojiPanel
            v-model:tab="emojiTab"
            :stickers="stickers?.items ?? []"
            :loaded="!!stickers?.loaded"
            :failed="!!stickers?.failed"
            :adding="stickers?.adding ?? 0"
            @emoji="insertEmoji"
            @send-sticker="sendSticker"
            @add-sticker="emit('addSticker', $event)"
            @delete-sticker="emit('deleteSticker', $event)"
            @move-sticker="(id, to) => emit('moveSticker', id, to)"
            @need-stickers="emit('needStickers')"
          />
        </ImPop>
        <button
          v-if="members.length"
          type="button"
          class="ib"
          aria-label="提及成员"
          title="提及成员"
          @click="typeAt"
        >
          <span class="at-sign">@</span>
        </button>
        <button
          type="button"
          class="ib"
          :class="{ 'is-on': filesOn }"
          aria-label="发送文件"
          title="发送文件"
          :aria-pressed="filesOn ? 'true' : undefined"
          @click="pickFiles"
        >
          <ImIcon
            name="file"
            :size="20"
          />
        </button>
        <button
          type="button"
          class="ib"
          aria-label="截图"
          title="截图"
          @click="emit('capture')"
        >
          <ImIcon
            name="screenshot"
            :size="20"
          />
        </button>
        <button
          type="button"
          class="ib"
          aria-label="聊天记录"
          title="聊天记录"
          @click="emit('history')"
        >
          <ImIcon
            name="history"
            :size="20"
          />
        </button>
        <span
          v-if="filesOn"
          class="dh"
          :title="`可直接把文件拖到这里 · 单个文件最大 ${maxFileText || '4 GB'}`"
        >可直接把文件拖到这里 · 单个文件最大 {{ maxFileText || '4 GB' }}</span>
        <span class="sp" />
        <span
          v-if="writing?.problem"
          class="hint ell"
          :title="writing.problem"
        >AI 写作 · {{ writing.problem }}</span>
        <template v-else-if="writing">
          <span
            v-if="!writingOn && !filesOn"
            class="hint ell"
          >选中文字后点「AI 写作」，或按 <kbd>Ctrl J</kbd></span>
          <button
            type="button"
            class="btn btn-ai btn-soft aiw"
            :aria-expanded="!!writingOn"
            title="AI 写作（Ctrl + J）"
            @mousedown.prevent
            @click="toggleWriting($event.detail === 0)"
          >
            <ImIcon
              name="spark"
              :size="16"
            />
            AI 写作
          </button>
        </template>
        <button
          type="button"
          class="btn btn-p"
          :disabled="!canSend"
          @click="send"
        >
          发送
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.cmp {
  position: relative;
  flex: none;
  padding: 4px 24px 20px;
}
.cbox {
  position: relative;
  padding: 12px 12px 8px 16px;
  border: 1px solid var(--cbox-ln);
  border-radius: var(--r-card);
  background: var(--cbox);
  box-shadow: var(--cbox-sh);
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.cbox textarea {
  width: 100%;
  height: 22px;
  padding: 0;
  border: 0;
  resize: none;
  background: none;
  font-size: 14px;
  line-height: 22px;
  color: var(--ink);
  outline: none;
  overflow-y: auto;
}
.cbox textarea::placeholder {
  color: var(--ink3);
}
.ai-pub {
  margin: 0;
}
.qbar {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: -4px -4px 0 -8px;
  padding: 4px 4px 4px 12px;
  border-radius: var(--r-ctl-sm);
  background: var(--bub);
  font-size: 13px;
  line-height: 20px;
  color: var(--ink2);
}
.qbar > :first-child {
  flex: none;
  color: var(--ink3);
}
.qbar > span {
  flex: 1;
  min-width: 0;
}
.qbar b {
  font-weight: 500;
  color: var(--ink);
}
.tools {
  display: flex;
  align-items: center;
  gap: 4px;
  margin-left: -8px;
}
.tools .ib {
  color: var(--ink3);
}
.tools .sp {
  flex: 1;
}
/* 发送文件按钮按下（传输列表展开）+ 拖放说明（原型 FileTransfer） */
.tools .ib.is-on {
  background: var(--bl-bg);
  color: var(--link);
}
.dh {
  min-width: 0;
  margin: 0 8px;
  overflow: hidden;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
  text-overflow: ellipsis;
  white-space: nowrap;
}
.hint {
  max-width: 300px;
  margin-right: 8px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
  white-space: nowrap;
}
.aiw[aria-expanded='true'] {
  border-color: var(--am-btn);
  background: var(--am-bg);
}
.tools .btn {
  margin-right: 4px;
}
.tools .btn-p {
  width: 84px;
  margin-right: 0;
}
.at-sign {
  position: relative;
  top: -2px;
  font-size: 17px;
  line-height: 1;
  font-weight: 500;
}
/* @ 成员选择：贴着光标，在输入框上方 */
.at-panel {
  position: absolute;
  bottom: calc(100% - 8px);
  z-index: 5;
  max-height: 280px;
  overflow-y: auto;
}
/* 人多时滚动，不把每行压扁 */
.at-panel > * {
  flex: none;
}
.at-panel > button {
  height: 36px;
}
.at-panel > button > :first-child {
  margin: 0 6px 0 4px;
}
.at-ai {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  border-radius: 6px;
  background: var(--am-bg);
  color: var(--am);
}
.at-off {
  display: flex;
  align-items: center;
  height: 36px;
  margin: 0;
  padding: 0 10px;
  color: var(--ink3);
}
.at-off > :first-child {
  margin: 0 6px 0 4px;
}
.at-all {
  margin-left: auto;
  padding-left: 16px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
</style>
