<script setup lang="ts">
/**
 * AI 助手页的聊天区（原型 AI 的 .aip）：头部（标题、最近时间、模型来源、更多）+ 问答 + 输入区；问文件库时右侧是出处。
 * 会话、消息从 session 拿，正在生成的回答从 im/ai.ts 拿。用不了时输入区换成原因，历史照常看。
 */
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import type { AISource } from '@im/protocol'
import { aiEnded, aiModelSource, dayLabel, formatClock, messageTime, type StoredConversation, type StoredMessage } from '@im/core'
import { im } from '../client'
import ForwardDialog from '../chat/ForwardDialog.vue'
import MessageRow from '../chat/MessageRow.vue'
import VirtualList from '../chat/VirtualList.vue'
import { buildRows, withAiTasks, type MessageVM, type RowContext, type RowVM } from '../chat/rows'
import { useStream } from '../chat/stream'
import ImDialog from '../components/ImDialog.vue'
import ImIcon from '../components/ImIcon.vue'
import ImPop from '../components/ImPop.vue'
import { openLink } from '../files/links'
import { aiAppId, aiModels, aiProblem, aiStatus, aiTaskList, chatMayUsePublic, chatModel, pickedModel, useAiStatus } from '../im/ai'
import { aiMode, kbSpaces, openAiChat } from '../im/ai-mode'
import { blockedOffline } from '../im/direct'
import { prefs } from '../im/prefs'
import {
  activeConvId,
  activeConversation,
  activeMessages,
  aiConvs,
  avatarOf,
  engine,
  locateMessage,
  meId,
  names,
  originalText,
  recall,
  recallWindowMs,
} from '../im/session'
import AiComposer from './AiComposer.vue'
import { openSource } from '../preview/state'
import { tier } from '../shell/tier'
import KbRange from './KbRange.vue'
import RenameDialog from './RenameDialog.vue'
import { recheckSpaces } from './range'
import SourcesPanel from './SourcesPanel.vue'
import { ask, askedIn, broughtAsk, busyQuestions, chatTitle, featureName, leftAsk, refreshAfterRefusal, regenerate, removeChat, resendAsk, stopTask } from './chats'

/** 列表里的那份随时更新（改名、自动取的标题、最后一条）；刚打开、从列表移除的只有单独取的那份。 */
const conv = computed(() => aiConvs.value.find((c) => c.id === activeConvId.value) ?? activeConversation.value)

useAiStatus()
const problem = computed(() => aiProblem(aiMode.value))
const last = computed(() => conv.value?.last_msg as StoredMessage | undefined)
// 打开以前的对话：接着用它最近一次的模式和检索范围，资料、消息晚到时再看一次
const found = computed(() => askedIn(activeConvId.value, conv.value, activeMessages.value, aiTaskList.value))
watch([activeConvId, found], () => openAiChat(activeConvId.value, found.value), { immediate: true })

const wallNow = ref(Date.now())
const clock = setInterval(() => (wallNow.value = Date.now()), 60_000)
// 提问没被接受：多半是额度用完、模型停了，或指定的空间没有权限了，重新取一次
const offSend = engine.onSendState((s) => {
  if (s.status !== 'failed' || s.convId !== activeConvId.value) return
  refreshAfterRefusal()
  recheckSpaces()
})
onBeforeUnmount(() => {
  clearInterval(clock)
  offSend()
})

const rows = computed<RowVM[]>(() => {
  if (!activeConvId.value) return []
  const ctx: RowContext = {
    meId: meId.value,
    nameOf: names.value.nameOf,
    roleOf: () => undefined,
    caps: undefined,
    reads: [],
    serverNow: im.serverNow() - Date.now() + wallNow.value, // 和 wallNow 同一时刻的
    wallNow: wallNow.value,
    recallWindowMs: recallWindowMs.value,
    originalText,
    ai: { appId: aiAppId.value, group: false, canAsk: (feature) => !aiProblem(feature), busy: busyQuestions() },
  }
  return withAiTasks(buildRows(activeMessages.value, ctx), activeMessages.value, aiTaskList.value.filter((t) => t.convId === activeConvId.value), ctx)
})
const { list, highlightKey, unseen, targetKey, onReachTop, onShort, onReached, onBottom, onRange, scrollBottom } = useStream(conv, rows)

const subtitle = computed(() => {
  const n = aiStatus.value?.kb_space_count
  if (!last.value) return aiMode.value === 'kb' ? ['知识库问答', n ? `检索你有权限的 ${n} 个空间` : ''].filter(Boolean).join(' · ') : '每个对话各自带上下文，互不影响'
  const at = messageTime(last.value)
  // 会话上的最后一条只有摘要要用的内容，检索范围看消息本身
  const full = activeMessages.value.find((m) => m.id === last.value!.id) ?? last.value
  const kb = aiMode.value === 'kb' && full.ai?.kb
  return [featureName(aiMode.value), `${dayLabel(at, wallNow.value)} ${formatClock(at)}`, kb && `检索${kb.space_ids?.length ? '指定' : '你有权限'}的 ${kb.space_count} 个空间`].filter(Boolean).join(' · ')
})

// ---- 出处栏：默认是最近一个回答的，点了别的回答的就换成它；1K 以下的窗口点了才打开 ----

const picked = shallowRef<{ key: string; sources: AISource[]; no: number }>()
const latest = computed(() => activeMessages.value.reduce<StoredMessage | undefined>((found, m) => (m.ai && !m.recalled ? m : found), undefined))
const sourcesOpen = ref(tier.value !== 'narrow')
const cited = computed(() => {
  if (!sourcesOpen.value) return undefined
  const m = latest.value
  return picked.value ?? (m?.ai?.sources?.length ? { key: m.id, sources: m.ai.sources, no: 0 } : undefined)
})
watch([activeConvId, tier], () => (sourcesOpen.value = tier.value !== 'narrow'))
watch(() => latest.value?.id, () => (picked.value = undefined))

function pickSource(source: AISource, vm: MessageVM): void {
  picked.value = { key: vm.key, sources: vm.ai!.sources!, no: source.no }
  sourcesOpen.value = true
}

// ---- 提问 ----

const text = ref('')
const composer = ref<{ focus: () => void }>()
const asking = ref(false)
let left = false
onBeforeUnmount(() => (left = true))
watch(activeConvId, () => composer.value?.focus())
onMounted(() => {
  composer.value?.focus()
  text.value = broughtAsk.value
  broughtAsk.value = ''
  if (!problem.value) void send()
  takeLeft()
})
// 离开又回来以后才知道没问成
watch(leftAsk, takeLeft)

function takeLeft(): void {
  if (text.value || leftAsk.value?.epoch !== engine.epoch) return
  text.value = leftAsk.value.question
  leftAsk.value = undefined
}

async function send(): Promise<void> {
  const question = text.value.trim()
  if (!question || asking.value) return
  const [epoch, fresh] = [engine.epoch, !activeConvId.value]
  asking.value = true
  // 新对话要先建好，慢的时候问题还没显示在上面，先留在输入框里
  if (!fresh) text.value = ''
  const ok = await ask(question)
  asking.value = false
  if (left) {
    if (!ok && epoch === engine.epoch) leftAsk.value = { question, epoch }
    return
  }
  const same = text.value.trim() === question
  if (ok && fresh && same) text.value = ''
  if (!ok && (same || !text.value)) text.value = question
  scrollBottom()
}

// ---- 转发、重命名、删除 ----

const forwarding = shallowRef<{ msgIds: string[]; brief: string }>()
const menuOpen = ref(false)
const renaming = shallowRef<StoredConversation>()
const removing = shallowRef<StoredConversation>()
const busy = ref(false)
/** 有没生成完的回答：删除时会一起停下。 */
const generating = computed(() => aiTaskList.value.some((t) => t.convId === removing.value?.id && !aiEnded(t)))

watch(activeConvId, () => (forwarding.value = undefined))

function forward(vm: MessageVM): void {
  if (vm.forward !== 'none' && !blockedOffline()) forwarding.value = { msgIds: [vm.key], brief: `${vm.senderName}：${vm.text}` }
}

async function confirmRemove(): Promise<void> {
  if (!removing.value || busy.value) return
  busy.value = true
  if (await removeChat(removing.value)) removing.value = undefined
  busy.value = false
}
</script>

<template>
  <main class="pane">
    <header class="pnh">
      <div class="tt">
        <h2 class="ell">
          {{ chatTitle(conv) }}
        </h2>
        <p class="num">
          {{ subtitle }}
        </p>
      </div>
      <div class="act">
        <span
          v-if="chatModel"
          class="mbdg ell"
        ><ImIcon
          :name="chatModel.is_public ? 'globe' : 'shield-check'"
          :size="14"
        />{{ aiModelSource(chatModel) }}</span>
        <ImPop
          v-if="conv"
          :open="menuOpen"
          placement="bottom-end"
          role="menu"
          label="对话操作"
          focus-on-open
          @close="menuOpen = false"
        >
          <template #trigger>
            <button
              type="button"
              class="ib"
              aria-label="更多"
              aria-haspopup="menu"
              :aria-expanded="menuOpen"
              @click="menuOpen = !menuOpen"
            >
              <ImIcon
                name="more"
                :size="20"
              />
            </button>
          </template>
          <div class="menu">
            <button
              type="button"
              role="menuitem"
              @click="menuOpen = false; blockedOffline() || (renaming = conv)"
            >
              <ImIcon
                name="mark-text"
                :size="16"
              />重命名
            </button>
            <button
              type="button"
              role="menuitem"
              class="dg"
              @click="menuOpen = false; blockedOffline() || (removing = conv)"
            >
              <ImIcon
                name="trash"
                :size="16"
              />删除
            </button>
          </div>
        </ImPop>
      </div>
    </header>

    <div class="cbody">
      <VirtualList
        v-if="activeConvId"
        :key="activeConvId"
        ref="list"
        :items="rows"
        :item-key="(row) => row.key"
        :estimate="120"
        :target-key="targetKey"
        :floating="(row) => row.kind === 'date'"
        class="stream"
        @reach-top="onReachTop"
        @short="onShort"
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
            ai-page
            :source-no="cited?.key === item.key ? cited.no : undefined"
            @source="pickSource"
            @recall="(vm) => recall(activeConvId, vm.key)"
            @reedit="(t) => (text = t)"
            @resend="(vm) => resendAsk(vm.key)"
            @locate="(seq, msgId) => locateMessage(activeConvId, seq, msgId)"
            @open-link="openLink"
            @forward="forward"
            @stop-ai="stopTask"
            @regenerate="regenerate"
          />
        </template>
      </VirtualList>
      <div
        v-else
        class="emp"
      >
        <span class="empi"><ImIcon
          name="spark"
          :size="28"
        /></span>
        <template v-if="aiMode === 'kb'">
          <b>想从文件库里找什么？</b>
          <p>只检索你有权限查看的文件，回答附上出处。文件库里找不到依据时会直接说明。</p>
        </template>
        <template v-else>
          <b>有什么可以帮你？</b>
          <p>问任何问题，或让 AI 帮你写作、翻译。回答由 AI 生成，仅供参考。</p>
        </template>
      </div>
      <button
        v-if="unseen"
        type="button"
        class="btn new-msgs num"
        @click="scrollBottom"
      >
        <ImIcon
          name="chevron-down"
          :size="16"
        />{{ unseen }} 条新消息
      </button>
    </div>

    <div
      v-if="problem"
      class="off"
      role="status"
    >
      <ImIcon
        name="info"
        :size="16"
      />{{ problem }}
    </div>
    <AiComposer
      v-else
      ref="composer"
      v-model="text"
      :send-key="prefs.sendKey"
      :models="aiModels"
      :current="chatModel"
      :may-use-public="chatMayUsePublic"
      :kb="aiMode === 'kb'"
      @send="send"
      @pick="pickedModel = $event"
    >
      <template
        v-if="aiMode === 'kb'"
        #range
      >
        <KbRange
          v-model="kbSpaces"
          :total="aiStatus?.kb_space_count"
        />
      </template>
    </AiComposer>
  </main>

  <SourcesPanel
    v-if="cited"
    :key="cited.key"
    :sources="cited.sources"
    :current="cited.no"
    @open="openSource"
    @close="sourcesOpen = false"
  />

  <ForwardDialog
    v-if="forwarding"
    :conv-id="activeConvId"
    :msg-ids="forwarding.msgIds"
    :brief="forwarding.brief"
    mode="each"
    title="转发"
    @close="forwarding = undefined"
  />
  <RenameDialog
    v-if="renaming"
    :conv="renaming"
    @close="renaming = undefined"
  />
  <ImDialog
    v-if="removing"
    title="删除对话"
    :body="`“${chatTitle(removing)}”会从你的对话列表里移除，不能恢复。${generating ? '正在生成的回答会一起停下。' : ''}`"
    confirm-text="删除"
    danger
    :busy="busy"
    @confirm="confirmRemove"
    @cancel="removing = undefined"
  />
</template>

<style scoped>
.act {
  min-width: 0;
}
.mbdg {
  height: 24px;
  max-width: 360px;
  padding: 0 8px;
  border-radius: var(--r-sm);
  background: var(--am-tile);
  color: var(--am-tx);
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  line-height: 18px;
  font-weight: 500;
  white-space: nowrap;
}
.mbdg svg {
  flex: none;
  color: var(--am);
}
.cbody {
  position: relative;
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}
.stream {
  flex: 1;
  min-height: 0;
  padding-top: 24px;
}
.emp {
  margin: auto;
}
.empi {
  background: var(--am-tile);
  color: var(--am);
}
.new-msgs {
  position: absolute;
  right: 24px;
  bottom: 12px;
}
.off {
  flex: none;
  margin: 4px 24px 20px;
  padding: 12px 16px;
  border: 1px solid var(--cbox-ln);
  border-radius: var(--r-card);
  background: var(--cbox);
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 14px;
  line-height: 22px;
  color: var(--ink2);
}
.off svg {
  flex: none;
  color: var(--ink3);
}
</style>
