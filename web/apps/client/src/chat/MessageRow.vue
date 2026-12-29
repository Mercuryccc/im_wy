<script setup lang="ts">
/**
 * 消息流里的一行：日期分隔线、系统提示（含“你撤回了一条消息 · 重新编辑”）、消息。
 * 消息分他人的（头像 + 姓名 / 角色 / 时间 + 气泡）和本人的（蓝色气泡 + 左侧一列：操作“…”、已读人数）。
 * 操作菜单和已读名单是浮层；撤回项带剩余时间，只对本人在撤回时限内的消息或群主 / 群管理员显示。
 * 图片、文件、聊天记录、应用发的卡片和链接用卡片显示，Markdown 在气泡里显示；表情消息按原图显示（不带气泡，动图照常播放），图片和表情的菜单里有“添加到表情”。
 * 只显示和抛出事件，数据来自 chat/rows.ts 的显示数据。
 */
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { STICKER_BOX, fitImage, recallWindowText, type DirectReceiving } from '@im/core'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import ImMarkdown from '../components/ImMarkdown'
import ImPop from '../components/ImPop.vue'
import { copyText } from '../im/clipboard'
import { toast } from '../im/notify'
import AiAnswer from './AiAnswer.vue'
import AppCard from './AppCard.vue'
import FileCard from './FileCard.vue'
import ImageCard from './ImageCard.vue'
import ReadList from './ReadList.vue'
import RecordCard from './RecordCard.vue'
import StickerThumb from './StickerThumb.vue'
import UploadCard from './UploadCard.vue'
import type { AISource } from '@im/protocol'
import type { AskAgain, MessageVM, RowVM } from './rows'

const REMIND_LIMIT_MS = 3 * 86_400_000

const props = defineProps<{
  vm: RowVM
  avatarOf: (userId: number) => number | undefined
  nameOf: (userId: number) => string | undefined
  /** 跳转到的消息高亮一下。 */
  highlight: boolean
  /** 本机当前时间（毫秒），判断消息是否还能提醒未读。 */
  now: number
  /** 文件消息：本人秒传发出的、本次打开页面后点过下载的。 */
  fileState?: { instant: boolean; downloaded: boolean; interrupted?: boolean; saved?: boolean; stored?: string; direct?: { path?: string; sealed?: true; canReceive: boolean; refused?: true; receiving?: DirectReceiving } }
  /** 正在多选。 */
  selecting?: boolean
  selected?: boolean
  /** AI 助手页：回答底部放“复制”“转发”“重新生成”，不能多选。 */
  aiPage?: boolean
  /** AI 助手页：右侧正在看这个回答的哪个出处。 */
  sourceNo?: number
}>()

const emit = defineEmits<{
  /** 点了别人的头像：弹出小资料卡。 */
  person: [userId: number, name: string, anchor: HTMLElement]
  quote: [vm: MessageVM]
  recall: [vm: MessageVM]
  reedit: [text: string, msgId: string]
  resend: [vm: MessageVM]
  remind: [vm: MessageVM, userIds?: number[]]
  locate: [seq: number | undefined, msgId: string]
  preview: [vm: MessageVM]
  /** 存入文件库。 */
  store: [vm: MessageVM]
  /** 点了正文里的网址：本服务器的文件库地址在应用内打开。 */
  openLink: [e: MouseEvent, href: string]
  forward: [vm: MessageVM]
  /** 从这一条开始多选。 */
  select: [vm: MessageVM]
  /** 多选时点了这一行。 */
  toggle: [vm: MessageVM]
  openImage: [vm: MessageVM]
  /** 点开聊天记录。 */
  openRecord: [vm: MessageVM]
  download: [vm: MessageVM]
  /** 桌面端：打开已下载文件所在的文件夹。 */
  reveal: [vm: MessageVM]
  pauseUpload: [id: string]
  resumeUpload: [id: string]
  cancelUpload: [id: string]
  /** 图片、表情消息“添加到表情”。 */
  addSticker: [vm: MessageVM]
  stopAi: [taskId: string]
  regenerate: [ask: AskAgain, taskId?: string]
  /** 点了知识库回答的出处。 */
  source: [source: AISource, vm: MessageVM]
}>()

const msg = computed(() => (props.vm.kind === 'message' ? props.vm : undefined))
/** 用卡片显示的消息：图片、文件。 */
const card = computed(() => {
  const f = msg.value?.file
  return f && (f.kind === 'image' || f.kind === 'file') ? f : undefined
})
/** 应用发的卡片、链接。 */
const appCard = computed(() => (msg.value?.app && msg.value.app.kind !== 'markdown' ? msg.value.app : undefined))
const markdown = computed(() => (msg.value?.app?.kind === 'markdown' ? msg.value.app.text : undefined))
/** 表情消息：按原图比例缩进 160 × 160。 */
const sticker = computed(() => {
  const f = msg.value?.file
  return f?.kind === 'sticker' ? f : undefined
})
const stickerSize = computed(() => {
  const f = sticker.value
  const size = f ? fitImage(f.width, f.height, STICKER_BOX, 24) : undefined
  return size ? { width: `${size.width}px`, height: `${size.height}px` } : { width: '120px', height: '120px' }
})
/** 能“添加到表情”：已上传的图片、表情。 */
const canAddSticker = computed(() => {
  const f = msg.value?.file
  return !!f && (f.kind === 'image' || f.kind === 'sticker') && f.id > 0
})
const menuOpen = ref(false)
const readsOpen = ref(false)
/** 本人消息距离撤回时限还剩多少毫秒；菜单打开期间每秒更新。 */
const leftMs = ref(0)
let timer: ReturnType<typeof setInterval> | undefined

function syncLeft(): void {
  const deadline = msg.value?.recallDeadline
  leftMs.value = deadline === undefined ? -1 : deadline - Date.now()
}

watch(menuOpen, (open) => {
  if (timer) clearInterval(timer)
  timer = undefined
  if (!open) return
  syncLeft()
  timer = setInterval(() => {
    const counting = leftMs.value > 0
    syncLeft()
    // 开着的时候到了时限：收起菜单。原来就没有倒计时的（没有时限，或早就过了）不管
    if (counting && leftMs.value <= 0 && msg.value?.recallDeadline !== undefined) {
      menuOpen.value = false
      toast(`超过 ${recallWindowText(msg.value.recallWindowMs)}，不能再撤回`, 'warn')
    }
  }, 1000)
})

onBeforeUnmount(() => {
  if (timer) clearInterval(timer)
})

const showRecall = computed(() => !!msg.value?.canRecall && (msg.value.recallDeadline === undefined || leftMs.value > 0))

/** 菜单里至少有一项才给“…”。 */
const hasMenu = computed(() => {
  const m = msg.value
  return !!m && (m.canQuote || m.forward !== 'none' || !!m.copy || canAddSticker.value || (card.value?.id ?? 0) > 0 || m.canRecall || m.recallDeadline !== undefined)
})

const leftLabel = computed(() => {
  if (leftMs.value <= 0 || msg.value?.recallDeadline === undefined) return ''
  const total = Math.ceil(leftMs.value / 1000)
  if (total >= 3600) return `剩 ${Math.floor(total / 3600)} 小时 ${Math.floor((total % 3600) / 60)} 分`
  const minutes = Math.floor(total / 60)
  const seconds = total % 60
  return minutes > 0 ? `剩 ${minutes} 分 ${seconds} 秒` : `剩 ${seconds} 秒`
})

const canRemind = computed(() => !!msg.value && props.now - msg.value.createdAt <= REMIND_LIMIT_MS)

/** 勾没勾以容器说的为准：选满 100 条时没选上，要把勾去掉。 */
function onToggle(e: Event): void {
  if (msg.value) emit('toggle', msg.value)
  void nextTick(() => ((e.target as HTMLInputElement).checked = !!props.selected))
}

function openMenu(): void {
  readsOpen.value = false
  menuOpen.value = !menuOpen.value
}

function openReads(): void {
  menuOpen.value = false
  readsOpen.value = !readsOpen.value
}

async function copy(): Promise<void> {
  menuOpen.value = false
  const ok = await copyText(msg.value?.copy ?? '')
  toast(ok ? '已复制' : '复制失败，请手动选择文字', ok ? 'ok' : 'bad')
}
</script>

<template>
  <div
    class="row"
    :class="{ hl: highlight, slt: selecting && msg }"
  >
    <!-- 多选：整行都是勾选框，盖住消息里原来能点的地方 -->
    <label
      v-if="selecting && msg"
      class="ck pk"
      :title="msg.forward === 'none' ? '还没发出去或没有上传完的消息不能转发' : undefined"
    >
      <input
        type="checkbox"
        :checked="selected"
        :disabled="msg.forward === 'none'"
        :aria-label="`选择 ${msg.senderName}：${msg.text}`"
        @change="onToggle"
      ><i />
    </label>
    <div
      v-if="vm.kind === 'date'"
      class="dv"
    >
      {{ vm.label }}
    </div>

    <div
      v-else-if="vm.kind === 'system'"
      :class="['sys', vm.icon ? 'dgs' : 'rcl']"
    >
      <ImIcon
        v-if="vm.icon"
        :name="vm.icon"
        :size="14"
      />
      <span :class="{ num: vm.icon }">{{ vm.text }}</span>
      <button
        v-if="vm.canReedit"
        type="button"
        class="btn btn-t btn-sm"
        @click="emit('reedit', vm.originalText, vm.key)"
      >
        重新编辑
      </button>
    </div>

    <div
      v-else-if="vm.kind === 'upload'"
      class="mine"
    >
      <UploadCard
        :snap="vm.snap"
        @pause="emit('pauseUpload', $event)"
        @resume="emit('resumeUpload', $event)"
        @cancel="emit('cancelUpload', $event)"
      />
    </div>

    <div
      v-else-if="vm.kind === 'message' && vm.mine"
      class="mine ma"
    >
      <div class="mcol">
        <template v-if="card">
          <button
            v-if="vm.quote"
            type="button"
            class="qt qf"
            @click="emit('locate', vm.quote.seq, vm.quote.msgId)"
          >
            <b>{{ vm.quote.who }}</b>
            <span class="ell">{{ vm.quote.text }}</span>
          </button>
          <ImageCard
            v-if="card.kind === 'image'"
            :class="{ pending: vm.state === 'sending' }"
            :file="card"
            :direct="fileState?.direct"
            @open="emit('openImage', vm)"
            @receive="emit('download', vm)"
          />
          <FileCard
            v-else
            :class="{ pending: vm.state === 'sending' }"
            :file="card"
            mine
            :instant="!!fileState?.instant"
            :downloaded="!!fileState?.downloaded"
            :interrupted="fileState?.interrupted"
            :saved="!!fileState?.saved"
            :stored="fileState?.stored"
            :direct="fileState?.direct"
            :sending="vm.state === 'sending'"
            @download="emit('download', vm)"
            @reveal="emit('reveal', vm)"
            @preview="emit('preview', vm)"
            @store="emit('store', vm)"
          />
        </template>
        <div
          v-else-if="sticker"
          class="stk-msg"
          :class="{ pending: vm.state === 'sending' }"
          :style="stickerSize"
        >
          <StickerThumb
            :file-id="sticker.id"
            original
          />
        </div>
        <RecordCard
          v-else-if="vm.record"
          :class="{ pending: vm.state === 'sending' }"
          :record="vm.record"
          @open="emit('openRecord', vm)"
        />
        <AiAnswer
          v-else-if="vm.ai"
          :vm="vm.ai"
          @open="(e, href) => emit('openLink', e, href)"
          @source="(s) => emit('source', s, vm as MessageVM)"
        />
        <AppCard
          v-else-if="appCard"
          :class="{ pending: vm.state === 'sending' }"
          :view="appCard"
          :from="vm.from"
          @open="(e, href) => emit('openLink', e, href)"
        />
        <div
          v-else
          class="bub my"
          :class="{ pending: vm.state === 'sending' }"
        >
          <button
            v-if="vm.quote"
            type="button"
            class="qt"
            @click="emit('locate', vm.quote.seq, vm.quote.msgId)"
          >
            <b>{{ vm.quote.who }}</b>
            <span class="ell">{{ vm.quote.text }}</span>
          </button>
          <ImMarkdown
            v-if="markdown !== undefined"
            :text="markdown"
            @open="(e, href) => emit('openLink', e, href)"
          />
          <template v-else-if="vm.segments.length">
            <template
              v-for="(seg, i) in vm.segments"
              :key="i"
            >
              <a
                v-if="seg.type === 'link'"
                :href="seg.href"
                target="_blank"
                rel="noopener noreferrer"
                @click="emit('openLink', $event, seg.href)"
                @auxclick="emit('openLink', $event, seg.href)"
              >{{ seg.text }}</a>
              <span
                v-else-if="seg.type === 'mention'"
                class="at"
                :class="{ ai: seg.ai }"
              >{{ seg.text }}</span>
              <template v-else>
                {{ seg.text }}
              </template>
            </template>
          </template>
          <span
            v-else
            class="other"
          >{{ vm.summary }}</span>
        </div>
        <span
          v-if="vm.state === 'sending'"
          class="stt"
        >
          <ImIcon
            name="history"
            :size="14"
          />发送中…
        </span>
        <span
          v-else-if="vm.state === 'failed'"
          class="stt tx-bad"
        >
          {{ vm.error || '发送失败' }}
          <button
            type="button"
            class="btn btn-t btn-sm"
            @click="emit('resend', vm)"
          >
            重发
          </button>
        </span>
      </div>
      <div class="mside">
        <ImPop
          v-if="hasMenu"
          :open="menuOpen"
          role="menu"
          label="消息操作"
          focus-on-open
          @close="menuOpen = false"
        >
          <template #trigger>
            <button
              type="button"
              class="ib sm mo"
              aria-label="消息操作"
              aria-haspopup="menu"
              :aria-expanded="menuOpen"
              @click="openMenu"
            >
              <ImIcon
                name="more"
                :size="18"
              />
            </button>
          </template>
          <div class="menu cm">
            <button
              v-if="vm.canQuote"
              type="button"
              role="menuitem"
              @click="menuOpen = false; emit('quote', vm)"
            >
              <ImIcon
                name="reply"
                :size="16"
              />引用回复
            </button>
            <button
              v-if="vm.forward !== 'none'"
              type="button"
              role="menuitem"
              @click="menuOpen = false; emit('forward', vm)"
            >
              <ImIcon
                name="forward"
                :size="16"
              />转发
            </button>
            <button
              v-if="vm.forward !== 'none' && !aiPage"
              type="button"
              role="menuitem"
              @click="menuOpen = false; emit('select', vm)"
            >
              <ImIcon
                name="multi-select"
                :size="16"
              />多选
            </button>
            <button
              v-if="card && card.id > 0"
              type="button"
              role="menuitem"
              @click="menuOpen = false; emit('store', vm)"
            >
              <ImIcon
                name="store"
                :size="16"
              />存入文件库
            </button>
            <button
              v-if="card && card.id > 0"
              type="button"
              role="menuitem"
              @click="menuOpen = false; emit('download', vm)"
            >
              <ImIcon
                name="download"
                :size="16"
              />下载
            </button>
            <button
              v-if="canAddSticker"
              type="button"
              role="menuitem"
              @click="menuOpen = false; emit('addSticker', vm)"
            >
              <ImIcon
                name="emoji"
                :size="16"
              />添加到表情
            </button>
            <button
              v-if="vm.copy"
              type="button"
              role="menuitem"
              @click="copy"
            >
              <ImIcon
                name="copy"
                :size="16"
              />复制
            </button>
            <template v-if="showRecall || msg?.recallDeadline !== undefined">
              <hr v-if="showRecall">
              <button
                v-if="showRecall"
                type="button"
                class="dg"
                role="menuitem"
                @click="menuOpen = false; emit('recall', vm)"
              >
                <ImIcon
                  name="recall"
                  :size="16"
                />撤回<span
                  v-if="leftLabel"
                  class="kd num"
                >{{ leftLabel }}</span>
              </button>
              <p class="mnote">
                发出 {{ recallWindowText(vm.recallWindowMs) }}内可撤回。群主和群管理员可随时撤回群内任何人的消息，原内容保留在服务器。
              </p>
            </template>
          </div>
        </ImPop>
        <span
          v-if="vm.direct && !vm.state"
          class="rd dlv num"
          :class="vm.direct.tone"
        ><ImIcon
          :name="vm.direct.tone === 'ok' ? 'check-circle' : vm.direct.tone === 'bad' ? 'warn' : 'clock'"
          :size="14"
        />{{ vm.direct.text }}</span>
        <span
          v-if="vm.peerRead !== undefined && !vm.direct"
          class="rd dlv"
        ><ImIcon
          v-if="vm.peerRead"
          name="check-read"
          :size="14"
        />{{ vm.peerRead ? '已读' : '未读' }}</span>
        <ImPop
          v-if="vm.read"
          :open="readsOpen"
          label="已读名单"
          @close="readsOpen = false"
        >
          <template #trigger>
            <button
              type="button"
              class="rd num"
              aria-haspopup="dialog"
              :aria-expanded="readsOpen"
              @click="openReads"
            >
              <ImIcon
                name="check-read"
                :size="14"
              />
              {{ vm.read.read.length }} 人已读
            </button>
          </template>
          <ReadList
            :read="vm.read.read"
            :unread="vm.read.unread"
            :name-of="nameOf"
            :avatar-of="avatarOf"
            :can-remind="canRemind"
            @remind="(ids) => { readsOpen = false; emit('remind', vm as MessageVM, ids) }"
            @close="readsOpen = false"
          />
        </ImPop>
      </div>
    </div>

    <div
      v-else
      class="msg"
      :class="{ aim: vm.ai }"
    >
      <button
        v-if="vm.senderKind === 'user' && vm.senderId !== undefined"
        type="button"
        class="fcb"
        :aria-label="`查看 ${vm.senderName} 的资料`"
        @click="emit('person', vm.senderId, vm.senderName, $event.currentTarget as HTMLElement)"
      >
        <ImFace
          :name="vm.senderName"
          :size="36"
          :user="{ id: vm.senderId, avatar_ver: avatarOf(vm.senderId) }"
        />
      </button>
      <ImFace
        v-else
        :name="vm.senderName"
        :shape="vm.tag === 'AI' ? 'ai' : 'square'"
        :icon="vm.icon"
        :size="36"
      />
      <div class="mb">
        <span class="who">
          <b>{{ vm.senderName }}</b>
          <span
            v-if="vm.roleTag"
            class="tg"
          >{{ vm.roleTag }}</span>
          <span
            v-if="vm.tag"
            class="tg"
            :class="{ am: vm.tag === 'AI' }"
          >{{ vm.tag }}</span>
          <span class="num">{{ vm.time }}</span>
          <ImPop
            v-if="!vm.ai?.live && hasMenu"
            :open="menuOpen"
            role="menu"
            label="消息操作"
            focus-on-open
            @close="menuOpen = false"
          >
            <template #trigger>
              <button
                type="button"
                class="ib sm mo"
                aria-label="消息操作"
                aria-haspopup="menu"
                :aria-expanded="menuOpen"
                @click="openMenu"
              >
                <ImIcon
                  name="more"
                  :size="18"
                />
              </button>
            </template>
            <div class="menu cm">
              <button
                v-if="vm.canQuote"
                type="button"
                role="menuitem"
                @click="menuOpen = false; emit('quote', vm)"
              >
                <ImIcon
                  name="reply"
                  :size="16"
                />引用回复
              </button>
              <button
                v-if="vm.forward !== 'none'"
                type="button"
                role="menuitem"
                @click="menuOpen = false; emit('forward', vm)"
              >
                <ImIcon
                  name="forward"
                  :size="16"
                />转发
              </button>
              <button
                v-if="vm.forward !== 'none' && !aiPage"
                type="button"
                role="menuitem"
                @click="menuOpen = false; emit('select', vm)"
              >
                <ImIcon
                  name="multi-select"
                  :size="16"
                />多选
              </button>
              <button
                v-if="card && card.id > 0"
                type="button"
                role="menuitem"
                @click="menuOpen = false; emit('store', vm)"
              >
                <ImIcon
                  name="store"
                  :size="16"
                />存入文件库
              </button>
              <button
                v-if="card && card.id > 0"
                type="button"
                role="menuitem"
                @click="menuOpen = false; emit('download', vm)"
              >
                <ImIcon
                  name="download"
                  :size="16"
                />下载
              </button>
              <button
                v-if="canAddSticker"
                type="button"
                role="menuitem"
                @click="menuOpen = false; emit('addSticker', vm)"
              >
                <ImIcon
                  name="emoji"
                  :size="16"
                />添加到表情
              </button>
              <button
                v-if="vm.copy"
                type="button"
                role="menuitem"
                @click="copy"
              >
                <ImIcon
                  name="copy"
                  :size="16"
                />复制
              </button>
              <template v-if="showRecall || msg?.recallDeadline !== undefined">
                <hr v-if="showRecall">
                <button
                  v-if="showRecall"
                  type="button"
                  class="dg"
                  role="menuitem"
                  @click="menuOpen = false; emit('recall', vm)"
                >
                  <ImIcon
                    name="recall"
                    :size="16"
                  />撤回<span
                    v-if="leftLabel"
                    class="kd num"
                  >{{ leftLabel }}</span>
                </button>
                <p class="mnote">
                  发出 {{ recallWindowText(vm.recallWindowMs) }}内可撤回。群主和群管理员可随时撤回群内任何人的消息，原内容保留在服务器。
                </p>
              </template>
            </div>
          </ImPop>
        </span>
        <template v-if="card">
          <button
            v-if="vm.quote"
            type="button"
            class="qt qf"
            @click="emit('locate', vm.quote.seq, vm.quote.msgId)"
          >
            <b>{{ vm.quote.who }}</b>
            <span class="ell">{{ vm.quote.text }}</span>
          </button>
          <ImageCard
            v-if="card.kind === 'image'"
            :file="card"
            :direct="fileState?.direct"
            @open="emit('openImage', vm)"
            @receive="emit('download', vm)"
          />
          <FileCard
            v-else
            :file="card"
            :mine="false"
            :instant="false"
            :downloaded="!!fileState?.downloaded"
            :interrupted="fileState?.interrupted"
            :saved="!!fileState?.saved"
            :stored="fileState?.stored"
            :direct="fileState?.direct"
            :sending="false"
            @download="emit('download', vm)"
            @reveal="emit('reveal', vm)"
            @preview="emit('preview', vm)"
            @store="emit('store', vm)"
          />
        </template>
        <div
          v-else-if="sticker"
          class="stk-msg"
          :style="stickerSize"
        >
          <StickerThumb
            :file-id="sticker.id"
            original
          />
        </div>
        <RecordCard
          v-else-if="vm.record"
          :record="vm.record"
          @open="emit('openRecord', vm)"
        />
        <AiAnswer
          v-else-if="vm.ai"
          :vm="vm.ai"
          :actions="aiPage"
          :source-no="sourceNo"
          @open="(e, href) => emit('openLink', e, href)"
          @source="(s) => emit('source', s, vm as MessageVM)"
          @locate="(seq, msgId) => emit('locate', seq, msgId)"
          @copy="copy"
          @forward="emit('forward', vm)"
          @stop="vm.ai.taskId && emit('stopAi', vm.ai.taskId)"
          @regenerate="vm.ai.again && emit('regenerate', vm.ai.again, vm.ai.taskId)"
        />
        <AppCard
          v-else-if="appCard"
          :view="appCard"
          :from="vm.from"
          @open="(e, href) => emit('openLink', e, href)"
        />
        <div
          v-else
          class="bub"
          :class="{ other: !vm.segments.length && markdown === undefined }"
        >
          <button
            v-if="vm.quote"
            type="button"
            class="qt"
            @click="emit('locate', vm.quote.seq, vm.quote.msgId)"
          >
            <b>{{ vm.quote.who }}</b>
            <span class="ell">{{ vm.quote.text }}</span>
          </button>
          <ImMarkdown
            v-if="markdown !== undefined"
            :text="markdown"
            @open="(e, href) => emit('openLink', e, href)"
          />
          <template v-else-if="vm.segments.length">
            <template
              v-for="(seg, i) in vm.segments"
              :key="i"
            >
              <a
                v-if="seg.type === 'link'"
                :href="seg.href"
                target="_blank"
                rel="noopener noreferrer"
                @click="emit('openLink', $event, seg.href)"
                @auxclick="emit('openLink', $event, seg.href)"
              >{{ seg.text }}</a>
              <span
                v-else-if="seg.type === 'mention'"
                class="at"
                :class="{ ai: seg.ai }"
              >{{ seg.text }}</span>
              <template v-else>
                {{ seg.text }}
              </template>
            </template>
          </template>
          <span
            v-else
            class="other"
          >{{ vm.summary }}</span>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.row {
  padding: 0 calc(24px - var(--sbw, 0px)) 16px 24px;
  border-radius: var(--r-card);
}
.row.hl {
  animation: row-flash 2s ease-out;
}
@keyframes row-flash {
  0%,
  50% {
    background: var(--sel);
  }
  100% {
    background: transparent;
  }
}
/* 多选：左边留出勾选框的位置 */
.row.slt {
  position: relative;
  padding-left: 56px;
}
.pk {
  position: absolute;
  inset: 0 0 8px;
  z-index: 3;
  padding: 10px 24px;
  align-items: flex-start;
}
.pk:hover {
  background: color-mix(in srgb, var(--hv) 60%, transparent);
}
.row.slt .mo.mo {
  display: none;
}
/* 消息行（原型 ModeLight 的 .msg / .mine / .bub …） */
.msg {
  display: flex;
  gap: 12px;
  max-width: 680px;
}
.fcb {
  flex: none;
  align-self: flex-start;
  display: flex;
  padding: 0;
  border: 0;
  border-radius: 50%;
  background: none;
  font: inherit;
}
/* AI 的回答：琥珀区块比气泡宽 */
.msg.aim {
  max-width: 800px;
}
.aim .mb {
  flex: 1;
}
.mb {
  min-width: 0;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 4px;
}
.who {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.who b {
  font-size: 13px;
  font-weight: 500;
  color: var(--ink2);
}
.bub {
  /* 代码块的长行不换行：不能把气泡撑出聊天区 */
  max-width: min(560px, 100%);
  padding: 10px 16px;
  border: 1px solid var(--bub-ln);
  border-radius: 6px var(--r-bub) var(--r-bub) var(--r-bub);
  background: var(--bub);
  font-size: 14px;
  line-height: 22px;
  color: var(--ink);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  text-align: left;
}
/* 2K：气泡最多宽到 720，整行（头像、已读一列）跟着放宽 */
.t2k .bub {
  max-width: min(720px, 100%);
}
.t2k .msg,
.t2k .mine {
  max-width: 840px;
}
.t2k .mcol {
  max-width: 720px;
}
.bub.other {
  color: var(--ink2);
}
/* 只在发送中变淡：没发出去的要一直留着给人看，旁边已经有红字和“重发” */
.bub.pending,
.card.pending,
.stk-msg.pending {
  opacity: 0.7;
}
/* 表情消息：不带气泡和卡片，按原图显示 */
.stk-msg {
  flex: none;
  border-radius: var(--r-ctl-sm);
  overflow: hidden;
}
/* 图片、文件消息的引用：放在卡片上方 */
.qt.qf {
  width: auto;
  max-width: 400px;
  margin: 0;
}
.mine {
  display: flex;
  flex-direction: row-reverse;
  align-items: flex-end;
  gap: 12px;
  max-width: 680px;
  margin-left: auto;
}
.ma {
  position: relative;
  z-index: 2;
  align-items: stretch;
}
.mcol {
  min-width: 0;
  /* 上限写在这一列上，不写在气泡上：气泡用带百分比的上限时，这一列会比气泡宽，已读就离远了 */
  max-width: 560px;
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 4px;
}
.mside {
  position: relative;
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  justify-content: space-between;
  gap: 4px;
}
.bub.my {
  max-width: 100%;
  border-color: var(--me);
  border-radius: var(--r-bub) 6px var(--r-bub) var(--r-bub);
  background: var(--me);
  color: var(--on-me);
}
.bub.my a {
  color: inherit;
  text-decoration: underline;
}
.rd {
  height: 28px;
  padding: 0 4px;
  margin-right: -4px;
  border: 0;
  border-radius: var(--r-ctl-sm);
  background: none;
  display: flex;
  align-items: center;
  gap: 4px;
  font-size: 12px;
  line-height: 18px;
  white-space: nowrap;
  color: var(--ink3);
}
.rd > :first-child {
  color: var(--link);
}
.rd:hover {
  background: var(--hv);
}
.rd[aria-expanded='true'] {
  color: var(--link);
}
/* 直连消息的投递情况（原型 Offline 的 .dlv）：和已读人数同一个位置 */
.rd.dlv {
  cursor: default;
}
.rd.dlv:hover {
  background: none;
}
.dlv.q svg,
.dlv.bad svg {
  color: inherit;
}
.dlv.ok svg {
  color: var(--ok-tx);
}
.dlv.q {
  color: var(--info-tx);
}
.dlv.bad {
  color: var(--bad-tx);
}
/* “已切换到局域网直连”（原型的 .sys.dgs）：居中的小字 */
.sys.dgs {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink2);
}
.sys.dgs svg {
  flex: none;
  color: var(--warn);
}
.stt.tx-bad {
  color: var(--bad-tx);
}
.at {
  color: var(--link);
  font-weight: 500;
}
.at.ai {
  color: var(--am-tx);
}
.bub.my .at {
  color: inherit;
  font-weight: 600;
}
.qt {
  display: flex;
  gap: 8px;
  width: 100%;
  margin: 0 0 4px;
  padding: 0 0 0 8px;
  border: 0;
  border-left: 2px solid var(--qt-ln);
  background: none;
  font: inherit;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
  text-align: left;
  cursor: pointer;
  white-space: normal;
}
.qt b {
  flex: none;
  font-weight: 500;
  color: var(--ink2);
}
.qt:hover span {
  text-decoration: underline;
}
.bub.my .qt {
  color: var(--on-me);
  border-left-color: var(--on-me);
  opacity: 0.9;
}
.bub.my .qt b {
  color: inherit;
}
.stt {
  display: flex;
  align-items: center;
  gap: 4px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
/* 系统消息（原型的 .sys）：居中的灰色小字，“你创建了群聊”“你撤回了一条消息”都是这一种 */
.sys.rcl {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
  text-align: center;
}
.sys.rcl > span {
  min-width: 0;
  overflow-wrap: anywhere;
}
/* 操作“…”：消息行悬停、键盘聚焦或菜单打开时出现 */
.mo {
  display: none;
  color: var(--ink3);
}
/* 出现时不撑高姓名这一行，下面的内容不跳动 */
.who .mo {
  margin-block: -5px;
}
.row:hover .mo,
.row:focus-within .mo,
.mo[aria-expanded='true'] {
  display: inline-flex;
}
.mo[aria-expanded='true'] {
  background: var(--hv);
  color: var(--ink);
}
.cm {
  width: 256px;
}
.kd {
  margin-left: auto;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.mnote {
  margin: 4px 0 0;
  padding: 8px 12px 6px;
  border-top: 1px solid var(--hl);
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
  white-space: normal;
}
</style>
