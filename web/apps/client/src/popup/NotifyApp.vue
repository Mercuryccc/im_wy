<script setup lang="ts">
/**
 * 右下角提醒（原型「Windows 桌面端：托盘与消息提醒」的 .stk / .ntf）：应用名、时间、通知设置、关闭；
 * 头像、标题、内容，点开跳到那条消息；单聊可以直接快速回复，回复后显示“已回复 某某 · 打开会话”。
 * 卡片由主窗口经 Rust 排队交过来（desktop/notify.ts → notify_show → notify_take），最多叠 3 张；
 * 一般的停 6 秒、@我和公告停 12 秒，鼠标停在卡片上、正在打字或输入框里有字时不消失。
 */
import { nextTick, onMounted, reactive, ref } from 'vue'
import AppLogo from '../components/AppLogo.vue'
import ImIcon from '../components/ImIcon.vue'
import { emitTo, invoke, listen } from '../desktop/bridge'
import type { NotifyCard, NotifyReplied } from './types'

const MARGIN = 16
const MAX = 3
const LIFE_MS = 6_000
const STRONG_MS = 12_000
const SENT_MS = 4_000

interface Item extends NotifyCard {
  state: 'idle' | 'sending' | 'sent' | 'failed'
  draft: string
  error: string
  hovered: boolean
  typing: boolean
  timer?: ReturnType<typeof setTimeout>
}

const items = ref<Item[]>([])
const stack = ref<HTMLElement>()

function find(key: string): Item | undefined {
  return items.value.find((i) => i.key === key)
}

function schedule(it: Item): void {
  clearTimeout(it.timer)
  // 鼠标停在卡片上、正在打字、输入框里有没发出去的字、正在发送：不消失
  if (it.hovered || it.typing || it.draft.trim() || it.state === 'sending') return
  const ms = it.state === 'sent' ? SENT_MS : it.strong ? STRONG_MS : LIFE_MS
  it.timer = setTimeout(() => dismiss(it.key), ms)
}

function hold(it: Item, what: 'hovered' | 'typing', on: boolean): void {
  it[what] = on
  schedule(it)
}

/** 卡片变了：量好大小请 Rust 摆到右下角显示；没有卡片就隐藏窗口。 */
async function fit(): Promise<void> {
  await nextTick()
  const el = stack.value
  if (!items.value.length || !el) {
    await invoke('popup_hide').catch(() => undefined)
    return
  }
  const rect = el.getBoundingClientRect()
  await invoke('popup_show', { width: Math.ceil(rect.width) + MARGIN * 2, height: Math.ceil(rect.height) + MARGIN * 2 }).catch(() => undefined)
}

async function take(): Promise<void> {
  const cards = await invoke<NotifyCard[]>('notify_take').catch(() => [])
  if (!cards.length) return
  let list = items.value
  for (const card of cards) {
    const old = list.find((i) => i.key === card.key)
    if (old) clearTimeout(old.timer)
    list = [...list.filter((i) => i.key !== card.key), reactive({ ...card, state: 'idle', draft: '', error: '', hovered: false, typing: false }) as Item]
  }
  for (const gone of list.slice(0, -MAX)) clearTimeout(gone.timer)
  items.value = list.slice(-MAX)
  items.value.forEach(schedule)
  await fit()
}

function dismiss(key: string): void {
  const it = find(key)
  if (!it) return
  clearTimeout(it.timer)
  items.value = items.value.filter((i) => i.key !== key)
  void fit()
}

function open(it: Item): void {
  void emitTo('main', 'notify://open', { convId: it.convId, seq: it.seq, msgId: it.msgId }).catch(() => undefined)
  dismiss(it.key)
}

function settings(): void {
  void emitTo('main', 'notify://settings').catch(() => undefined)
}

function send(it: Item): void {
  const text = it.draft.trim()
  if (!text || it.state === 'sending') return
  it.state = 'sending'
  it.error = ''
  schedule(it)
  void emitTo('main', 'notify://reply', { key: it.key, convId: it.convId, text }).catch(() => {
    it.state = 'failed'
    it.error = '发送失败，请重试'
  })
}

function replied(r: NotifyReplied): void {
  const it = find(r.key)
  if (!it) return
  it.state = r.ok ? 'sent' : 'failed'
  if (r.ok) {
    it.draft = ''
    it.typing = false
  } else it.error = r.error || '发送失败，请重试'
  schedule(it)
  void fit()
}

onMounted(async () => {
  await listen('notify://card', () => void take()).catch(() => undefined)
  await listen<NotifyReplied>('notify://replied', replied).catch(() => undefined)
  // 窗口是第一张提醒到来时才建的：先把排着的取走
  await take()
})
</script>

<template>
  <div
    ref="stack"
    class="stk"
    aria-live="polite"
  >
    <section
      v-for="it in items"
      :key="it.key"
      class="ntf"
      :aria-label="`新消息：${it.title}`"
      @mouseenter="hold(it, 'hovered', true)"
      @mouseleave="hold(it, 'hovered', false)"
    >
      <div class="nth">
        <AppLogo :size="16" />
        <span class="ell">局域网聊天工作台</span>
        <span class="num">{{ it.time }}</span>
        <span class="fx" />
        <button
          type="button"
          class="ib sm"
          aria-label="通知设置"
          title="通知设置"
          @click="settings"
        >
          <ImIcon
            name="more"
            :size="16"
          />
        </button>
        <button
          type="button"
          class="ib sm"
          aria-label="关闭通知"
          @click="dismiss(it.key)"
        >
          <ImIcon
            name="close"
            :size="16"
          />
        </button>
      </div>
      <button
        type="button"
        class="ntb"
        @click="open(it)"
      >
        <span
          :class="it.group ? 'sq' : 'av'"
          :style="{ width: '36px', height: '36px', fontSize: '14px', background: it.color }"
        >{{ it.initial }}</span>
        <span class="ntx">
          <b class="ell">{{ it.title }}</b>
          <span>{{ it.body }}</span>
        </span>
      </button>
      <div
        v-if="it.state === 'sent'"
        class="nts"
      >
        <ImIcon
          name="check-circle"
          class="tx-ok"
          :size="16"
        />
        <span class="ell">已回复{{ it.title }}</span>
        <button
          type="button"
          class="lk"
          @click="open(it)"
        >
          打开会话
        </button>
      </div>
      <template v-else-if="it.reply">
        <form
          class="ntr"
          @submit.prevent="send(it)"
        >
          <label
            class="sr"
            :for="`qr-${it.key}`"
          >快速回复</label>
          <input
            :id="`qr-${it.key}`"
            v-model="it.draft"
            class="ipt ipt-sm"
            type="text"
            placeholder="快速回复"
            maxlength="2000"
            :disabled="it.state === 'sending'"
            @focus="hold(it, 'typing', true)"
            @input="schedule(it)"
            @blur="hold(it, 'typing', false)"
            @keydown.esc="dismiss(it.key)"
          >
          <button
            type="submit"
            class="btn btn-p"
            :disabled="it.state === 'sending'"
          >
            发送
          </button>
        </form>
        <div
          v-if="it.state === 'failed'"
          class="nts bad"
        >
          <ImIcon
            name="warn"
            :size="16"
          />
          <span class="ell">{{ it.error }}</span>
        </div>
      </template>
    </section>
  </div>
</template>

<style scoped>
.stk{width:364px;display:flex;flex-direction:column;gap:12px}
.ntf{padding:8px 8px 16px 16px;border-radius:var(--r-card);background:var(--ovl);box-shadow:0 0 0 1px var(--ovl-ln),var(--e4);display:flex;flex-direction:column;gap:8px}
.nth{display:flex;align-items:center;gap:8px;font-size:12px;line-height:18px;color:var(--ink3)}
.nth .fx{flex:1}
.nth .ib{color:var(--ink3)}
.ntb{padding:0 8px 0 0;border:0;background:none;font:inherit;text-align:left;cursor:pointer;display:flex;align-items:flex-start;gap:12px;color:var(--ink)}
.ntx{min-width:0;display:flex;flex-direction:column}
.ntx b{font-size:14px;line-height:22px;font-weight:500}
.ntx span{font-size:13px;line-height:20px;color:var(--ink2);display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden;overflow-wrap:anywhere}
.ntr{margin:4px 0 0;padding-right:8px;display:flex;gap:8px}
.ntr .ipt{flex:1;min-width:0}
.nts{margin-top:4px;padding:0 8px 0 0;height:32px;display:flex;align-items:center;gap:8px;font-size:13px;line-height:20px;color:var(--ink2)}
.nts.bad{margin-top:0;height:auto;color:var(--bad-tx)}
.nts .lk{margin-left:auto;font-size:13px}
</style>
