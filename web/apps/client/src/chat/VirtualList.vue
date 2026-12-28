<script setup lang="ts" generic="T">
/**
 * 虚拟列表（聊天区消息流、大群成员列表共用；验收项：1 万条消息滚动不卡）。
 *
 * - 行高先用估计值，渲染出来后用 ResizeObserver 实测并回写，总高度按实测值累加；
 * - 贴底跟随（stickToBottom，聊天流用）：用户本来在底部时，新消息、行高变化、窗口变化后仍贴在底部；用户往上翻了就不再跟随，回到底部再跟；
 * - 锚点保持：不在底部时内容有增减（向上翻历史、上面的行测出真实高度），让原来在视口顶部的那一行停在原处；
 * - scrollToKey：跳到某条消息（提醒未读、引用回复），把它放在视口上方约三分之一处。
 * 只负责滚动与可见范围，行的内容和样式由插槽给出。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'

const props = withDefaults(
  defineProps<{
    items: T[]
    itemKey: (item: T) => string
    /** 没实测到之前的行高估计。 */
    estimate?: number
    /** 视口上下各多渲染的距离（像素）。 */
    overscan?: number
    /** 要跳到的行；跳到后由容器把它清掉，避免之后的布局变化又跳回去。 */
    targetKey?: string
    /** 聊天流：最新在底部，打开时贴底、用户在底部时新消息来了跟着走；普通列表（成员名单）用 false，从顶部开始。 */
    stickToBottom?: boolean
    /** 会跟着更早的内容一起往上挪的行（日期分隔条：同一天更早的消息插在它下面），保持位置时不能认它。 */
    floating?: (item: T) => boolean
  }>(),
  { estimate: 64, overscan: 480, targetKey: undefined, stickToBottom: true, floating: undefined },
)

const emit = defineEmits<{
  /** 滚到接近顶部（向上翻历史）。 */
  reachTop: []
  /** 排好以后还不满一屏：没法滚，不会有 reachTop。 */
  short: []
  /** 视口里可见的行下标（含）变化；all 为 false 时表示只是部分可见。 */
  range: [first: number, last: number]
  /** 是否还在跟随，或正好在最底部；不在时来了新消息要提示。 */
  bottom: [atBottom: boolean]
  /** 已经跳到 targetKey 指定的行。 */
  reached: [key: string]
}>()

defineSlots<{ default(props: { item: T; index: number }): unknown }>()

/** 往下滚到离底部这么近就重新跟随。 */
const BOTTOM_SLACK = 48
const TOP_TRIGGER = 240

const el = ref<HTMLElement>()
const top = ref(0)
const viewH = ref(0)
/** 滚动条占的宽度：行的右内边距减掉它，自己的消息才和输入框对齐。 */
const barW = ref(0)
/** 前缀和：offsets[i] 是第 i 行的顶，最后一项是总高度。 */
const offsets = ref<number[]>([0])

const heights = new Map<string, number>()
const observed = new Map<string, HTMLElement>()
let prevKeys: string[] = []
let floats = new Set<string>()
let stick = props.stickToBottom
/**
 * 列表自己设的滚动位置：随后到来的 scroll 事件不是用户滚的，不据此改贴底状态。
 * 自己刚滚到底、scroll 事件还没到时，新行（比如刚发出的图片）先测出了实际高度，
 * 这时按位置判断会差几十像素，误当成用户往上翻了，之后就不再跟随。
 */
let ownScrollTop: number | undefined
let frame = 0
let pendingTarget: string | undefined
/**
 * 跳到的那一行：用户滚动、回到底部、末尾来了新行之前，每次布局都按它重新放位置。
 * 刚跳过去时下面的行高还是估的，按视口顶上那一行放，量出来以后会偏。
 */
let held: string | undefined
let pendingAnchor: { key: string; delta: number } | undefined
let layoutToken = 0

const total = computed(() => offsets.value[offsets.value.length - 1] ?? 0)

/** 这次要渲染的行：key、下标、位置都在渲染时定下来（卸载时 :ref 回调不能再回头按 props 取）。 */
const rendered = computed(() => {
  const { first, last } = win.value
  const out: Array<{ item: T; key: string; index: number; offset: number }> = []
  for (let i = first; i <= last; i++) {
    const item = props.items[i]
    if (item !== undefined) out.push({ item, key: props.itemKey(item), index: i, offset: offsets.value[i] ?? 0 })
  }
  return out
})

function heightOf(key: string): number {
  return heights.get(key) ?? props.estimate
}

function measure(): void {
  prevKeys = props.items.map(props.itemKey)
  floats = new Set(props.floating ? props.items.filter(props.floating).map(props.itemKey) : [])
  const out = [0]
  let sum = 0
  for (const key of prevKeys) {
    sum += heightOf(key)
    out.push(sum)
  }
  offsets.value = out
}

/** 顶边不超过 y 的最后一行下标（y 超出总高度时是最后一行）。 */
function indexAt(y: number): number {
  const o = offsets.value
  let lo = 0
  let hi = prevKeys.length - 1
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (o[mid + 1]! > y) hi = mid
    else lo = mid + 1
  }
  return Math.max(0, lo)
}

const win = computed(() => {
  void top.value
  void viewH.value
  void offsets.value
  if (!prevKeys.length) return { first: 0, last: -1 }
  const first = indexAt(Math.max(0, top.value - props.overscan))
  const last = indexAt(top.value + viewH.value + props.overscan)
  return { first, last: Math.max(first, last) }
})

function isAtBottom(slack = BOTTOM_SLACK): boolean {
  const node = el.value
  return !!node && node.scrollHeight - node.scrollTop - node.clientHeight < slack
}

/** 正好在最底部；缩放时的零头不算。 */
function atEnd(): boolean {
  return isAtBottom(2)
}

/** 记下现在在视口顶部的那一行及它相对视口顶的偏移，布局变化后把它放回原处。 */
function captureAnchor(): { key: string; delta: number } | undefined {
  if (!prevKeys.length) return undefined
  let idx = indexAt(top.value)
  while (idx < prevKeys.length - 1 && floats.has(prevKeys[idx]!)) idx++
  return { key: prevKeys[idx]!, delta: offsets.value[idx]! - top.value }
}

function publish(): void {
  const { first, last } = win.value
  // 可见范围不含预渲染的部分
  const o = offsets.value
  let visFirst = first
  let visLast = last
  while (visFirst <= visLast && o[visFirst + 1]! <= top.value) visFirst++
  while (visLast >= visFirst && o[visLast]! >= top.value + viewH.value) visLast--
  emit('range', visFirst, visLast)
  emit('bottom', stick || atEnd())
}

/**
 * 布局变化前记下位置。上一次记的还没用上（同一刻又来了一次布局，前一次作废）时不重记：
 * 那时行的位置已经是新的、滚动位置还是旧的，重记会认错行，翻历史时就跳到新取回的那一页最上面。
 */
function holdPlace(): void {
  readScroll() // 刚滚过、scroll 事件还没到：按现在的位置，不然会把人放回滚之前的地方
  if (!stick && pendingTarget === undefined && !pendingAnchor) pendingAnchor = captureAnchor()
}

/** 把一行放在视口上方约三分之一处；没有这一行时返回 false。 */
function placeAt(node: HTMLElement, key: string): boolean {
  const idx = prevKeys.indexOf(key)
  if (idx < 0) return false
  setScrollTop(node, Math.max(0, offsets.value[idx]! - Math.min(200, viewH.value * 0.3)))
  return true
}

async function layout(): Promise<void> {
  const token = ++layoutToken
  measure()
  await nextTick()
  if (token !== layoutToken || !el.value) return
  const node = el.value
  const anchor = pendingAnchor
  pendingAnchor = undefined
  const target = pendingTarget
  if (target !== undefined && placeAt(node, target)) {
    pendingTarget = undefined
    held = target
    stick = false
    top.value = node.scrollTop
    emit('reached', target)
    publish()
    return
  }
  if (stick) setScrollTop(node, node.scrollHeight)
  else if (held !== undefined && placeAt(node, held)) {
    // 已经放好
  } else if (anchor) {
    const idx = prevKeys.indexOf(anchor.key)
    if (idx >= 0) setScrollTop(node, Math.max(0, offsets.value[idx]! - anchor.delta))
  }
  top.value = node.scrollTop
  publish()
  if (short()) emit('short')
}

/** 有地方显示，内容却不满一屏。 */
function short(): boolean {
  const node = el.value
  return !!node && node.clientHeight > 0 && node.scrollHeight <= node.clientHeight
}

function setScrollTop(node: HTMLElement, value: number): void {
  node.scrollTop = value
  ownScrollTop = node.scrollTop
}

/** 按现在的滚动位置更新贴底状态。 */
function readScroll(): void {
  const node = el.value
  if (!node || node.scrollTop === top.value) return
  // 用户往上翻一点就不再跟着走，哪怕还没离开底部多远：生成回答时每来一段都贴一次底，慢慢翻会一直被拉回去。
  // 内容变矮、列表变高时浏览器也会把位置往上收，这时正好在最底部，不算
  const up = node.scrollTop < top.value
  const pulled = up && node.scrollHeight - node.scrollTop - node.clientHeight <= 1
  top.value = node.scrollTop
  if (node.scrollTop === ownScrollTop || (pulled && held !== undefined)) return
  held = undefined
  stick = props.stickToBottom && (!up || pulled) && isAtBottom()
}

function onScroll(): void {
  const node = el.value
  if (!node) return
  readScroll()
  ownScrollTop = undefined
  publish()
  if (node.scrollTop < TOP_TRIGGER) emit('reachTop')
}

/** 每个行 key 一个固定的 :ref 函数：函数不变时 Vue 不会在每次重渲染时先卸再挂。 */
const refFns = new Map<string, (node: unknown) => void>()
function refFor(key: string): (node: unknown) => void {
  let fn = refFns.get(key)
  if (!fn) {
    fn = (node) => observe(node, key)
    refFns.set(key, fn)
  }
  return fn
}

/** 行元素挂上或卸下时调用（卸下时 node 为 null）：登记后实测高度。 */
function observe(node: unknown, key: string): void {
  const elm = node as HTMLElement | null
  if (!elm) {
    const old = observed.get(key)
    if (old) {
      ro.unobserve(old)
      observed.delete(key)
    }
    return
  }
  const old = observed.get(key)
  if (old === elm) return
  if (old) ro.unobserve(old)
  observed.set(key, elm)
  ro.observe(elm)
}

const ro = new ResizeObserver((entries) => {
  let changed = false
  for (const entry of entries) {
    const key = (entry.target as HTMLElement).dataset.key
    if (!key) continue
    const h = Math.round(entry.borderBoxSize[0]?.blockSize ?? (entry.target as HTMLElement).getBoundingClientRect().height)
    if (h > 0 && heights.get(key) !== h) {
      heights.set(key, h)
      changed = true
    }
  }
  if (changed) relayout()
})

/** 行高实测值变了：保持位置重新布局（同一帧内多次回调合并成一次）。 */
function relayout(): void {
  if (frame) return
  frame = requestAnimationFrame(() => {
    frame = 0
    holdPlace()
    void layout()
  })
}

function measureView(node: HTMLElement): void {
  viewH.value = node.clientHeight
  barW.value = Math.max(0, node.offsetWidth - node.clientWidth)
}

const viewportRo = new ResizeObserver(() => {
  if (!el.value) return
  readScroll() // 变高时浏览器会把位置往上收，等下一帧又变矮了再看，就像是用户往上翻了
  measureView(el.value)
  relayout()
})

watch(
  () => props.items,
  () => {
    // 跳到指定的行后正好在最底部，也算在底部。等末尾来了新行才认：成员、已读回来时也会换一份内容相同的，这时行高可能还是估的
    readScroll()
    const last = props.items.at(-1)
    if (last !== undefined && props.itemKey(last) !== prevKeys.at(-1)) {
      // 跳到的那一行刚变高、还没重新布局（窗口最小化时会停在这一步）：按上次布局时的高度看是不是在最底部
      const end = atEnd() || (held !== undefined && total.value - top.value - viewH.value < 2)
      held = undefined
      if (props.stickToBottom && end) stick = true
    }
    holdPlace()
    void layout()
  },
)

watch(
  () => props.targetKey,
  (key) => {
    if (key === undefined) return
    pendingTarget = key
    void layout()
  },
)

function scrollToBottom(): void {
  held = undefined
  stick = true
  void nextTick(() => {
    if (el.value) setScrollTop(el.value, el.value.scrollHeight)
  })
}

onMounted(() => {
  if (!el.value) return
  measureView(el.value)
  viewportRo.observe(el.value)
  void layout()
})

onBeforeUnmount(() => {
  if (frame) cancelAnimationFrame(frame)
  ro.disconnect()
  viewportRo.disconnect()
  observed.clear()
  refFns.clear()
})

defineExpose({ scrollToBottom, short, atBottom: () => stick, atTop: () => !!el.value && el.value.scrollTop < TOP_TRIGGER })
</script>

<template>
  <div
    ref="el"
    class="vl"
    :style="{ '--sbw': `${barW}px` }"
    @scroll.passive="onScroll"
  >
    <div
      class="vl-pad"
      :style="{ height: `${total}px` }"
    >
      <div
        v-for="entry in rendered"
        :key="entry.key"
        :ref="refFor(entry.key)"
        class="vl-item"
        :data-key="entry.key"
        :style="{ transform: `translateY(${entry.offset}px)` }"
      >
        <slot
          :item="entry.item"
          :index="entry.index"
        />
      </div>
    </div>
  </div>
</template>

<style scoped>
.vl {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overflow-x: hidden;
  overflow-anchor: none;
}
.vl-pad {
  position: relative;
  width: 100%;
}
.vl-item {
  position: absolute;
  left: 0;
  right: 0;
}
</style>
