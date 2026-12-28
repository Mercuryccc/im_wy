<script setup lang="ts">
/**
 * 输入框上方的“AI 写作”（原型 AIWriting 的 .awp）：左边选写作方式，右边是结果。
 * 点了“替换”“插入”才放进输入框，不会自动发送。改写这几种要先选中文字；回复建议看这个会话最近的消息和已经写好的草稿。
 */
import { computed, nextTick, onMounted, ref } from 'vue'
import type { AIWritingRequest } from '@im/protocol'
import ImIcon from '../components/ImIcon.vue'
import type { IconName } from '../components/icons'
import { aiProblem, mayUsePublic, PUBLIC_NOTE } from '../im/ai'
import { translateTo, useWriting, type TextSpan } from './writing'

const props = defineProps<{
  convId: number
  /** 用键盘打开的：焦点进菜单。用鼠标时留在输入框，选中的文字才看得出来。 */
  keyboard: boolean
  selected?: TextSpan
  /** 输入框里的全部文字。 */
  draft: string
  /** 放进输入框；放不进去时返回原因。 */
  apply: (mode: 'replace' | 'insert', result: string, target?: TextSpan) => string | undefined
}>()
const emit = defineEmits<{ close: [] }>()

interface Action {
  key: string
  label: string
  icon: IconName
}
const actions = computed<Action[]>(() => {
  const text = props.selected?.text
  const reply: Action = { key: 'reply', label: '回复建议', icon: 'write-reply' }
  if (!text) return [reply]
  return [
    { key: 'rewrite', label: '改写', icon: 'write-rewrite' },
    { key: 'polish', label: '润色', icon: 'write-polish' },
    { key: 'shorten', label: '缩写', icon: 'write-shorten' },
    { key: 'expand', label: '扩写', icon: 'write-expand' },
    { key: 'translate', label: translateTo(text) === 'en' ? '翻译成英文' : '翻译成中文', icon: 'write-translate' },
    reply,
  ]
})

const { vm, run, again, stop } = useWriting()
/** 断线等用不了时：不能再发起，已经有的结果还能放进去。 */
const problem = computed(() => aiProblem('writing'))
/** 现在这份结果是哪种、针对哪段文字：之后另选了别的文字也不变。 */
const current = ref<{ key: string; label: string; target?: TextSpan }>()
const refused = ref<string>()
const menu = ref<HTMLElement>()

function start({ key, label }: Pick<Action, 'key' | 'label'>): void {
  const reply = key === 'reply'
  const target = reply ? (props.draft.trim() ? { start: 0, text: props.draft, all: true } : undefined) : props.selected
  const going = run({
    scene: 'chat',
    action: key,
    ...(target && { text: target.text }),
    ...(reply && { conv_id: props.convId }),
    ...(key === 'translate' && { target_lang: translateTo(target!.text) }),
  } satisfies AIWritingRequest)
  if (!going) return // 没发起：标题、针对的文字、结果都不变
  current.value = { key, label, target }
  refused.value = undefined
}

function redo(): void {
  // 回复建议按现在的草稿重新要，不然接着写过的一直换不掉
  if (current.value?.key === 'reply') start(current.value)
  else if (again()) refused.value = undefined
}

function use(mode: 'replace' | 'insert'): void {
  refused.value = props.apply(mode, vm.value!.text, current.value?.target)
}

function onMenuKey(e: KeyboardEvent): void {
  const step = { ArrowDown: 1, ArrowUp: -1 }[e.key]
  if (!step) return
  e.preventDefault()
  const items = [...menu.value!.querySelectorAll<HTMLElement>('[role=menuitemradio]')]
  items[(items.indexOf(document.activeElement as HTMLElement) + step + items.length) % items.length]?.focus()
}

onMounted(() => props.keyboard && nextTick(() => menu.value?.querySelector<HTMLElement>('[role=menuitemradio]')?.focus()))
</script>

<template>
  <section
    class="awp"
    aria-label="AI 写作"
    @keydown.esc.stop.prevent="emit('close')"
  >
    <div
      ref="menu"
      class="awm"
      role="menu"
      aria-label="写作方式"
      @mousedown.prevent
      @keydown="onMenuKey"
    >
      <span class="lb">AI 写作</span>
      <p v-if="problem">
        {{ problem }}
      </p>
      <p v-else-if="!selected">
        在输入框里选中文字后，可以改写、润色、缩写、扩写和翻译
      </p>
      <template
        v-for="a in problem ? [] : actions"
        :key="a.key"
      >
        <hr v-if="a.key === 'reply'">
        <button
          type="button"
          role="menuitemradio"
          :aria-checked="current?.key === a.key"
          @click="start(a)"
        >
          <ImIcon
            :name="a.icon"
            :size="16"
          /><span>{{ a.label }}</span><ImIcon
            v-if="current?.key === a.key"
            name="check"
            :size="16"
            class="ok"
          />
        </button>
      </template>
    </div>
    <div
      class="aib awr"
      aria-live="polite"
      :aria-busy="!!vm?.status"
    >
      <div class="aibh">
        <span class="aic"><ImIcon
          name="spark"
          :size="16"
        /></span>
        <strong>{{ current?.label ?? 'AI 写作' }}</strong>
        <span class="fx" />
        <span
          v-if="vm?.source"
          class="tg am ell"
          :title="vm.source"
        >{{ vm.source }}</span>
      </div>
      <p
        v-if="!vm && !problem"
        class="awt idle"
      >
        {{ selected ? `已选中 ${[...selected.text].length} 个字，在左边选一种写作方式` : '回复建议会参考这个会话最近的 10 条消息和输入框里已经写好的内容' }}
      </p>
      <p
        v-if="vm?.text"
        class="awt"
      >
        {{ vm.text }}
      </p>
      <p
        v-if="vm?.status || vm?.problem || refused"
        class="num st-line"
        :class="{ 'tx-bad': vm?.problem || refused }"
        role="status"
      >
        {{ refused ?? vm?.problem ?? vm?.status }}
      </p>
      <div
        class="awa"
        @mousedown.prevent
      >
        <template v-if="vm?.ready">
          <button
            v-if="current?.target"
            type="button"
            class="btn btn-sm"
            @click="use('replace')"
          >
            替换
          </button>
          <button
            type="button"
            class="btn btn-sm"
            @click="use('insert')"
          >
            插入
          </button>
        </template>
        <button
          v-if="vm?.status"
          type="button"
          class="btn btn-sm"
          @click="stop"
        >
          停止生成
        </button>
        <button
          v-else-if="vm && !problem"
          type="button"
          class="btn btn-sm"
          @click="redo"
        >
          <ImIcon
            name="refresh"
            :size="14"
          />重新生成
        </button>
        <span class="fx" />
        <button
          type="button"
          class="btn btn-sm btn-g"
          @click="emit('close')"
        >
          {{ vm ? '放弃' : '关闭' }}
        </button>
      </div>
      <p class="cap">
        <template v-if="vm?.stopped">
          已停止生成 ·
        </template>由 AI 生成，仅供参考 · 确认后才放进输入框，不会自动发送<template v-if="mayUsePublic('writing')">
          · {{ PUBLIC_NOTE }}
        </template>
      </p>
    </div>
  </section>
</template>

<style scoped>
.awp {
  position: absolute;
  right: 24px;
  bottom: calc(100% + 4px);
  z-index: 5;
  width: 720px;
  max-width: calc(100% - 48px);
  display: flex;
  border-radius: var(--r-card);
  background: var(--ovl);
  box-shadow: 0 0 0 1px var(--ovl-ln), var(--pop-sh);
  overflow: hidden;
}
.awm {
  flex: 0 0 184px;
  padding: 4px;
  border-right: 1px solid var(--hl);
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.lb {
  padding: 8px 12px 4px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.awm p {
  margin: 0;
  padding: 0 12px 4px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.awm button {
  height: 36px;
  padding: 0 12px;
  border: 0;
  border-radius: var(--r-ctl-sm);
  background: none;
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink);
  text-align: left;
  white-space: nowrap;
}
.awm button > span {
  flex: 1;
}
.awm button > svg {
  flex: none;
  color: var(--ink3);
}
.awm button:hover,
.awm button[aria-checked='true'] {
  background: var(--hv);
}
.awm button[aria-checked='true'] {
  font-weight: 500;
}
.awm button > .ok {
  color: var(--link);
}
.awm hr {
  width: calc(100% - 16px);
  height: 1px;
  margin: 4px 8px;
  border: 0;
  background: var(--hl);
}
.awr {
  flex: 1;
  min-width: 0;
  padding: 12px 16px 14px;
  border: 0;
  border-radius: 0;
  gap: 10px;
}
.awr .tg {
  max-width: 260px;
}
.fx {
  flex: 1;
}
.awt {
  max-height: 220px;
  margin: 0;
  overflow-y: auto;
  font-size: 14px;
  line-height: 22px;
  color: var(--ink);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.idle {
  color: var(--ink2);
}
.st-line {
  margin: 0;
  font-size: 13px;
  line-height: 20px;
}
.st-line:not(.tx-bad) {
  color: var(--am-tx);
}
.awa {
  display: flex;
  align-items: center;
  gap: 8px;
}
.awa .btn svg {
  color: var(--ink3);
}
/* 这块底色比别处的 AI 卡片亮，--ink3 在深色下不够清楚 */
.cap {
  margin: auto 0 0;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink2);
}
</style>
