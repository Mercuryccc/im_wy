<script setup lang="ts">
/**
 * 搜索结果右侧的消息上下文（原型 Search 的 .info.ctx）：会话名、“定位到聊天”、命中消息前后的聊天
 * （命中那条是浅蓝气泡、关键词高亮）、这个会话里的其他结果。
 * 只负责显示和抛出事件：取前后的消息、拼每一行的文字都在容器（SearchPane）里。
 */
import { computed } from 'vue'
import type { HighlightPart } from '@im/core'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import HighlightText from './HighlightText.vue'

export interface ContextMessage {
  key: string
  /** 日期线：今天 / 昨天 / 12 月 10 日；同一天只在第一条前画一次。 */
  day: string
  mine: boolean
  /** 命中的那一条：浅蓝气泡。 */
  hit: boolean
  /** 发送者姓名（系统消息、本人的消息不用）。 */
  name: string
  userId?: number
  /** 10:42 */
  time: string
  parts: HighlightPart[]
  /** 系统消息：居中的一行，没有气泡。 */
  system?: string
}

export interface ContextOther {
  key: string
  parts: HighlightPart[]
  /** 李娜 · 今天 10:42 */
  meta: string
}

const props = defineProps<{
  title: string
  /** 命中那天的日期线，也写在副标题里。 */
  day: string
  messages: ContextMessage[]
  loading: boolean
  /** 前后的聊天没取到时的原因。 */
  error: string | undefined
  /** 这个会话里的其他结果（不含命中这条）。 */
  others: ContextOther[]
  avatarOf: (userId: number) => number | undefined
}>()

const emit = defineEmits<{ locate: []; pick: [key: string] }>()

type Line = { kind: 'date'; key: string; label: string } | { kind: 'message'; key: string; message: ContextMessage }

/** 消息按顺序排好，天与天之间插日期线。 */
const lines = computed<Line[]>(() => {
  const list: Line[] = []
  let day: string | undefined
  for (const message of props.messages) {
    if (message.day !== day) {
      day = message.day
      list.push({ kind: 'date', key: `d${message.day}`, label: message.day })
    }
    list.push({ kind: 'message', key: message.key, message })
  }
  return list
})
</script>

<template>
  <aside
    class="info ctx"
    aria-label="消息上下文"
  >
    <div class="inh">
      <div class="ctt">
        <h2 class="ell">
          {{ title }}
        </h2>
        <p class="num">
          {{ day }} · 命中消息前后的聊天
        </p>
      </div>
      <button
        type="button"
        class="btn btn-p"
        @click="emit('locate')"
      >
        定位到聊天
      </button>
    </div>

    <div class="ibody cxb">
      <p
        v-if="loading"
        class="cxz"
        role="status"
      >
        正在取命中消息前后的聊天…
      </p>
      <p
        v-else-if="error"
        class="cxz"
        role="status"
      >
        {{ error }}
      </p>
      <div
        v-else
        class="cxs"
      >
        <template
          v-for="line in lines"
          :key="line.key"
        >
          <div
            v-if="line.kind === 'date'"
            class="dv num"
          >
            {{ line.label }}
          </div>
          <template v-else>
            <div
              v-if="line.message.system"
              class="sys"
            >
              {{ line.message.system }}
            </div>
            <div
              v-else-if="line.message.mine"
              class="mine cxm"
            >
              <div class="mb">
                <span class="who"><span class="num">{{ line.message.time }}</span></span>
                <div
                  class="bub my"
                  :class="{ hit: line.message.hit }"
                >
                  <HighlightText :parts="line.message.parts" />
                </div>
              </div>
            </div>
            <div
              v-else
              class="msg"
            >
              <ImFace
                :name="line.message.name"
                :size="32"
                :user="line.message.userId !== undefined ? { id: line.message.userId, avatar_ver: avatarOf(line.message.userId) } : undefined"
              />
              <div class="mb">
                <span class="who">
                  <b>{{ line.message.name }}</b>
                  <span class="num">{{ line.message.time }}</span>
                </span>
                <div
                  class="bub"
                  :class="{ hit: line.message.hit }"
                >
                  <HighlightText :parts="line.message.parts" />
                </div>
              </div>
            </div>
          </template>
        </template>
      </div>

      <section class="card sec cxo">
        <div class="sech">
          <span class="lb">这个会话里的其他结果</span>
          <span class="t-cap c-ink3 num">{{ others.length }} 条</span>
        </div>
        <button
          v-for="other in others"
          :key="other.key"
          type="button"
          class="sm1"
          @click="emit('pick', other.key)"
        >
          <span class="ell num"><HighlightText :parts="other.parts" /></span>
          <small class="num">{{ other.meta }}</small>
        </button>
        <p
          v-if="!others.length"
          class="cxz"
        >
          没有其他结果。
        </p>
      </section>
    </div>

    <p class="cxn">
      <ImIcon
        name="info"
        :size="14"
      />
      <span>已撤回的消息不会出现在搜索结果里。<br>离线时只能搜索本机已缓存的记录。</span>
    </p>
  </aside>
</template>

<style scoped>
/* 右侧上下文：440（2K 480） */
.info.ctx {
  flex-basis: 440px;
}
.t2k .info.ctx {
  flex-basis: 480px;
}
.tnr .info.ctx {
  flex-basis: 360px;
}
.ctx .inh {
  gap: 12px;
}
.ctt {
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.ctt h2 {
  margin: 0;
  font-size: 16px;
  line-height: 24px;
  font-weight: 700;
}
.ctt p {
  margin: 0;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.cxb {
  overflow: auto;
  padding: 20px 20px 16px;
  gap: 20px;
}
.cxb > * {
  flex: none;
}
.cxs {
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.ctx .bub {
  max-width: 320px;
}
.bub.hit {
  border-color: var(--bl-ln);
  background: var(--bl-bg);
}
.cxm {
  align-self: flex-end;
}
.cxm .mb {
  align-items: flex-end;
}
.cxo {
  gap: 4px;
}
.cxo .sech {
  margin-bottom: 4px;
}
.sm1 {
  min-height: 52px;
  margin: 0 -8px;
  width: calc(100% + 16px);
  padding: 6px 8px;
  border: 0;
  border-radius: var(--r-ctl);
  background: none;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  text-align: left;
  color: var(--ink);
}
.sm1:hover {
  background: var(--hv);
}
.sm1 > span {
  max-width: 100%;
  font-size: 13px;
  line-height: 20px;
}
.sm1 small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.cxz {
  margin: 0;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
}
.cxn {
  flex: none;
  margin: 0;
  padding: 12px 20px;
  border-top: 1px solid var(--hl);
  display: flex;
  align-items: flex-start;
  gap: 8px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.cxn svg {
  flex: none;
  margin-top: 2px;
}

/* 气泡：同聊天区的 .msg / .mb / .who / .bub / .mine（原型 ModeLight） */
.msg {
  flex: none;
  display: flex;
  gap: 12px;
  max-width: 100%;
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
  padding: 10px 16px;
  border: 1px solid var(--bub-ln);
  border-radius: 6px var(--r-bub) var(--r-bub) var(--r-bub);
  background: var(--bub);
  font-size: 14px;
  line-height: 22px;
  color: var(--ink);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.bub.my {
  border-color: var(--me);
  border-radius: var(--r-bub) 6px var(--r-bub) var(--r-bub);
  background: var(--me);
  color: var(--on-me);
}
.mine {
  flex: none;
  display: flex;
  flex-direction: row-reverse;
  align-items: flex-end;
  gap: 12px;
  max-width: 100%;
}
.sys {
  flex: none;
  align-self: center;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
  text-align: center;
}
</style>
