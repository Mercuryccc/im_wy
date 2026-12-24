<script setup lang="ts">
/** AI 助手页的输入区（原型 AI 的 .cmp）：提问、选模型。只有默认的一个模型时不给选，只写明用的是哪个。 */
import { computed, nextTick, ref, watch } from 'vue'
import { TEXT_MAX, aiModelSource } from '@im/core'
import type { AIModelOption, AIModelUsed } from '@im/protocol'
import ImIcon from '../components/ImIcon.vue'
import ImPop from '../components/ImPop.vue'
import { toast } from '../im/notify'

const props = defineProps<{
  sendKey: 'enter' | 'ctrl-enter'
  models: AIModelOption[]
  /** 现在会用的模型。 */
  current: AIModelOption | AIModelUsed | undefined
  /** 内容可能发给第三方公网模型：现在的模型就是，或它用不了时会改用。 */
  mayUsePublic: boolean
  /** 问文件库：前面多一个检索范围（#range），问题短一些。 */
  kb?: boolean
}>()
const text = defineModel<string>({ required: true })
const emit = defineEmits<{ send: []; pick: [modelId: string] }>()

const MAX_HEIGHT = 200
/** 问文件库最多 2000 字（ai.md）。 */
const limit = computed(() => (props.kb ? 2000 : TEXT_MAX))
/** 写了长的再换到问文件库：说明一声，不截断。 */
const over = computed(() => text.value.length > limit.value)
const canSend = computed(() => !!text.value.trim() && !over.value)
const ta = ref<HTMLTextAreaElement>()
const menuOpen = ref(false)
const currentId = computed(() => (props.current && 'model_id' in props.current ? props.current.model_id : undefined))

function autoGrow(): void {
  const el = ta.value
  if (!el) return
  el.style.height = 'auto'
  el.style.height = `${Math.max(44, Math.min(el.scrollHeight, MAX_HEIGHT))}px`
}
watch(text, () => void nextTick(autoGrow))

function onKeydown(e: KeyboardEvent): void {
  // 输入法正在组字：回车是确认候选词，不处理
  if (e.isComposing || e.keyCode === 229 || e.key !== 'Enter' || e.shiftKey) return
  const ctrl = e.ctrlKey || e.metaKey
  if (props.sendKey === 'enter' ? ctrl || e.altKey : !ctrl) return
  e.preventDefault()
  if (canSend.value) emit('send')
}

/** 粘贴的放不下时浏览器只留前面的，说明一声。 */
function onPaste(e: ClipboardEvent): void {
  const el = ta.value
  const pasted = e.clipboardData?.getData('text/plain') ?? ''
  if (el && text.value.length - (el.selectionEnd - el.selectionStart) + pasted.length > limit.value) toast(`最多 ${limit.value} 字，超出的没有粘贴进来`, 'warn')
}

function note(m: AIModelOption): string {
  return [m.default ? '默认' : '', m.is_public ? '内容会脱敏后发给第三方模型' : m.provider, m.available ? '' : '暂不可用'].filter(Boolean).join(' · ')
}

function pick(m: AIModelOption): void {
  menuOpen.value = false
  emit('pick', m.model_id)
}

defineExpose({ focus: () => ta.value?.focus() })
</script>

<template>
  <div class="cmp">
    <div class="cbox">
      <label
        class="sr"
        for="ai-ask"
      >向 AI 助手提问</label>
      <textarea
        id="ai-ask"
        ref="ta"
        v-model="text"
        rows="2"
        :placeholder="kb ? '问文件库，例如：采购超过多少金额需要招标？' : '问任何问题，或让 AI 帮你写作、翻译'"
        :maxlength="limit"
        @keydown="onKeydown"
        @paste="onPaste"
      />
      <div class="tools">
        <slot name="range" />
        <ImPop
          v-if="models.length > 1 && current"
          :open="menuOpen"
          placement="top-start"
          role="menu"
          label="选择模型"
          focus-on-open
          @close="menuOpen = false"
        >
          <template #trigger>
            <button
              type="button"
              class="chip"
              aria-haspopup="menu"
              :aria-expanded="menuOpen"
              @click="menuOpen = !menuOpen"
            >
              <ImIcon
                name="spark"
                :size="16"
                class="spk"
              /><span class="ell"><b>模型：</b>{{ aiModelSource(current) }}{{ 'default' in current && current.default ? '（默认）' : '' }}</span><ImIcon
                name="chevron-down"
                :size="16"
              />
            </button>
          </template>
          <div class="menu mmenu">
            <span class="lb mh">选择模型</span>
            <button
              v-for="m in models"
              :key="m.model_id"
              type="button"
              role="menuitemradio"
              class="mo"
              :class="{ on: m.model_id === currentId }"
              :aria-checked="m.model_id === currentId"
              @click="pick(m)"
            >
              <span class="mt"><b>{{ m.name }}</b><small>{{ note(m) }}</small></span>
              <span
                class="tg"
                :class="{ am: !m.is_public }"
              >{{ m.is_public ? '第三方' : '内网平台' }}</span>
              <ImIcon
                v-if="m.model_id === currentId"
                name="check"
                :size="16"
              />
            </button>
            <hr>
            <p class="mf">
              第三方模型开启后，回答上会标注模型来源。
            </p>
          </div>
        </ImPop>
        <span
          v-else-if="current"
          class="help ell"
        >模型：{{ aiModelSource(current) }}（管理员配置）</span>
        <span
          v-if="mayUsePublic"
          class="help pub"
        >内容会脱敏后发给第三方模型</span>
        <span class="sp" />
        <span
          v-if="over"
          class="help pub"
          role="status"
        >问题最多 {{ limit }} 字，现在 {{ text.length }} 字</span>
        <button
          type="button"
          class="btn btn-p"
          :disabled="!canSend"
          @click="emit('send')"
        >
          发送
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.cmp {
  flex: none;
  padding: 4px 24px 20px;
}
.cbox {
  padding: 12px 12px 8px 16px;
  border: 1px solid var(--cbox-ln);
  border-radius: var(--r-card);
  background: var(--cbox);
  box-shadow: var(--cbox-sh);
  display: flex;
  flex-direction: column;
  gap: 8px;
}
textarea {
  width: 100%;
  height: 44px;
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
textarea::placeholder {
  color: var(--ink3);
}
.tools {
  display: flex;
  align-items: center;
  gap: 8px;
}
.sp {
  flex: 1;
}
.btn-p {
  width: 84px;
}
.pub {
  flex: none;
}
.chip {
  max-width: 420px;
}
.chip svg:last-child {
  color: var(--ink3);
}
.chip .spk {
  color: var(--am);
}
.chip[aria-expanded='true'] {
  border-color: var(--am-btn);
  background: var(--am-bg);
}
.mmenu {
  width: 380px;
  max-height: 60vh;
  overflow-y: auto;
}
.mh {
  padding: 8px 12px 4px;
}
.menu > .mo {
  flex: none;
  height: auto;
  min-height: 52px;
  padding: 8px 12px;
  gap: 12px;
}
.mt {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  white-space: normal;
  overflow-wrap: anywhere;
}
.mo b {
  font-size: 13px;
  line-height: 20px;
  font-weight: 500;
}
.mo small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.menu > .mo > svg {
  color: var(--link);
}
.mo.on {
  background: var(--hv);
}
.mf {
  margin: 0;
  padding: 4px 12px 8px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
</style>
