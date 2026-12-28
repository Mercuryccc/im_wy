<script setup lang="ts">
/**
 * AI 生成的内容（原型 AI、AIWriting 的琥珀区块 .aib）：正文、“由 AI 生成，仅供参考”和模型来源、能做的操作。
 * 排队、正在生成、没生成成的也用它；群里的上方写明回答的是哪个提问。
 */
import ImIcon from '../components/ImIcon.vue'
import ImMarkdown from '../components/ImMarkdown'
import { isAppLink } from '../files/app-link'
import AiSources from './AiSources.vue'
import type { AISource } from '@im/protocol'
import type { AiVM } from './rows'

defineProps<{
  vm: AiVM
  /** AI 助手页：底部放“复制”“转发”；聊天里在消息菜单里。 */
  actions?: boolean
  sourceNo?: number
}>()
const emit = defineEmits<{
  open: [e: MouseEvent, href: string]
  locate: [seq: number | undefined, msgId: string]
  copy: []
  forward: []
  regenerate: []
  source: [source: AISource]
  stop: []
}>()
</script>

<template>
  <section
    class="aib ansc"
    aria-label="AI 回答"
    :aria-busy="vm.live === 'streaming'"
  >
    <button
      v-if="vm.asked"
      type="button"
      class="ask"
      @click="emit('locate', vm.asked.seq, vm.asked.msgId)"
    >
      <b>{{ vm.asked.who }}</b>
      <span class="ell">{{ vm.asked.text }}</span>
    </button>
    <ImMarkdown
      v-if="vm.text"
      :class="{ live: vm.live === 'streaming' }"
      :text="vm.text"
      :cites="vm.sources?.map((s) => s.no)"
      :linkable="isAppLink"
      @open="(e, href) => emit('open', e, href)"
      @cite="(no) => emit('source', vm.sources!.find((s) => s.no === no)!)"
    />
    <AiSources
      v-if="vm.sources"
      :sources="vm.sources"
      :current="sourceNo"
      @open="emit('source', $event)"
    />
    <p
      v-if="vm.problem"
      class="bad"
      role="status"
    >
      <ImIcon
        name="warn"
        :size="16"
      />{{ vm.problem }}
    </p>
    <div
      v-if="!vm.problem || vm.text || vm.again"
      class="aft"
    >
      <span
        v-if="vm.text"
        class="cap num"
      >{{ vm.caption }}</span>
      <span
        v-if="vm.text || !vm.status"
        class="fx"
      />
      <template v-if="vm.status">
        <span
          class="gen num"
          role="status"
        ><span
          class="dots"
          aria-hidden="true"
        ><i /><i /><i /></span>{{ vm.status }}</span>
        <button
          v-if="vm.canStop"
          type="button"
          class="btn btn-sm"
          @click="emit('stop')"
        >
          <ImIcon
            name="stop"
            :size="14"
          />停止生成
        </button>
      </template>
      <span
        v-else
        class="ops"
      >
        <template v-if="actions && !vm.live">
          <button
            type="button"
            class="btn btn-sm btn-g"
            @click="emit('copy')"
          >
            <ImIcon
              name="copy"
              :size="14"
            />复制
          </button>
          <button
            type="button"
            class="btn btn-sm btn-g"
            @click="emit('forward')"
          >
            <ImIcon
              name="forward"
              :size="14"
            />转发
          </button>
        </template>
        <button
          v-if="vm.again"
          type="button"
          class="btn btn-sm btn-g"
          @click="emit('regenerate')"
        >
          <ImIcon
            name="refresh"
            :size="14"
          />重新生成
        </button>
      </span>
    </div>
  </section>
</template>

<style scoped>
.ansc {
  align-self: stretch;
  padding: 14px 16px 12px;
  gap: 12px;
  color: var(--ink);
}
.ask {
  position: relative;
  display: flex;
  gap: 8px;
  width: 100%;
  padding: 0 0 0 8px;
  border: 0;
  border-left: 2px solid var(--qt-ln);
  background: none;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
  text-align: left;
}
/* 看着是一行 20 高，能点的范围撑到 28 */
.ask::after {
  content: '';
  position: absolute;
  inset: -4px 0;
}
.ask b {
  flex: none;
  font-weight: 500;
  color: var(--ink2);
}
.ask:hover span {
  text-decoration: underline;
}
.bad {
  margin: 0;
  display: flex;
  align-items: flex-start;
  gap: 8px;
  font-size: 13px;
  line-height: 20px;
  color: var(--bad-tx);
}
.bad svg {
  flex: none;
  margin-top: 2px;
}
/* 正在生成：最后一段的末尾有光标 */
.live :deep(> p:last-child)::after,
.live :deep(> :last-child > li:last-child > p:last-child)::after {
  content: '';
  display: inline-block;
  width: 2px;
  height: 16px;
  margin-left: 2px;
  border-radius: 1px;
  background: var(--am);
  vertical-align: -3px;
}
.aft {
  min-height: 28px;
  padding-top: 8px;
  border-top: 1px solid var(--am-ln);
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px;
}
.aft:first-child {
  padding-top: 0;
  border-top: 0;
}
.fx {
  flex: 1;
}
.cap {
  min-width: 0;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.ops {
  margin-left: auto;
  display: inline-flex;
  gap: 4px;
}
.aib .btn-g {
  border-color: transparent;
}
.aib .btn-g:hover {
  background: var(--hv);
}
.aft .btn svg {
  color: var(--ink3);
}
.gen {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  margin-right: 8px;
  font-size: 12px;
  line-height: 18px;
  color: var(--am-tx);
}
.dots {
  display: inline-flex;
  gap: 3px;
}
.dots i {
  width: 4px;
  height: 4px;
  border-radius: 50%;
  background: var(--am);
  animation: ai-dot 1.2s infinite;
}
.dots i:nth-child(2) {
  animation-delay: 0.2s;
}
.dots i:nth-child(3) {
  animation-delay: 0.4s;
}
@keyframes ai-dot {
  0%,
  100% {
    opacity: 0.3;
  }
  40% {
    opacity: 1;
  }
}
@media (prefers-reduced-motion: reduce) {
  .dots i {
    animation: none;
  }
}
</style>
