<script setup lang="ts">
/**
 * 截图遮罩页（原型 Screenshot，「截图、标注与桌面端文件集成」）：每块显示器一个置顶的遮罩窗口，铺着截下的画面。
 *
 * - 拖动框选；拖拉伸点调整大小，拖选区内部移动；左上方显示截图的实际像素尺寸。
 * - 工具条在选区右下方：标注（矩形、箭头、文字、马赛克、撤销），保存（文件默认保存位置下的“截图”文件夹）、
 *   复制、取消、发送到当前会话。没有可以发消息的当前会话时不显示“发送到”（待确认）。
 * - 标注：选了工具后在选区里画，属性条在工具条下方；框选后默认不选工具（拖动选区内部是移动选区），
 *   再点一次已选的工具取消选择；已经有标注时不能在选区外重新框选（待确认）。Ctrl + Z 撤销。
 * - 双击选区或按 Enter 发送，Esc 取消（原型的操作提示）。
 * - 选区不跨显示器：在一块显示器上开始框选时，其他显示器上的选区清掉（Rust 广播 capture://claim）。
 * 坐标换算：截图是物理像素，页面是 CSS 像素，按“截图宽 ÷ 窗口宽”换算，缩放比例不同的显示器各自换算。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import ImIcon from '../components/ImIcon.vue'
import type { IconName } from '../components/icons'
import { invoke, listen, windowLabel } from '../desktop/bridge'
import { prefs } from '../im/prefs'
import {
  HANDLES,
  fromPoints,
  handlePoint,
  inside,
  move,
  resize,
  shotName,
  toPixels,
  toolbarAt,
  type Handle,
  type Rect,
} from './geometry'
import CaptureProps from './CaptureProps.vue'
import {
  BRUSHES,
  COLORS,
  FONT_SIZES,
  LINE_WIDTHS,
  MOSAIC_CELL,
  TEXT_PAD,
  TOOLS,
  cellColor,
  cellKey,
  cellsAlong,
  drawMarks,
  lineHeight,
  type ColorKey,
  type Level,
  type Mark,
  type Palette,
  type Point,
  type Tool,
} from './annotate'

interface FrameInfo {
  width: number
  height: number
  scale: number
  /** 发送到哪个会话（显示名）。 */
  target: string | null
}

type Drag =
  | { kind: 'create' | 'move'; x0: number; y0: number; start: Rect }
  | { kind: 'resize'; handle: Handle; x0: number; y0: number; start: Rect }
  /** 画标注（矩形、箭头、马赛克）。 */
  | { kind: 'mark'; origin: Point; last: Point }

/** 正在输入的文字标注（输入框，回车或点别处完成）。 */
interface Editing {
  id: number
  x: number
  y: number
  text: string
  color: string
  size: number
}

const TOOL_ICONS: Record<Tool, IconName> = {
  rect: 'mark-rect',
  arrow: 'mark-arrow',
  text: 'mark-text',
  mosaic: 'mark-mosaic',
}

/** 比这还小的选区当作误点（CSS 像素）。 */
const MIN_SIZE = 3

const index = Number(windowLabel().slice('capture-'.length))
const info = shallowRef<FrameInfo>()
const shot = ref<HTMLCanvasElement>()
const bar = ref<HTMLElement>()
const view = ref({ w: window.innerWidth, h: window.innerHeight })
const sel = ref<Rect | null>(null)
const dragging = ref(false)
const barSize = ref({ w: 0, h: 0 })
const busy = ref(false)
const notice = ref<{ text: string; ok: boolean } | null>(null)
let drag: Drag | null = null

const ink = ref<HTMLCanvasElement>()
const textInput = ref<HTMLInputElement>()
const tool = ref<Tool | ''>('')
const width = ref<Level>(1)
const brush = ref<Level>(1)
const size = ref<Level>(1)
const color = ref<ColorKey>('r')
const marks = shallowRef<Mark[]>([])
const editing = ref<Editing | null>(null)
/** 正在画的那一个标注（松开后放进 marks）。 */
let draft: Mark | null = null
let editSeq = 0
/** 截图的原始像素（RGBA），马赛克取色用。 */
let frame: Uint8ClampedArray | undefined
let palette: Palette | undefined
let unlisten: (() => void) | undefined
let barObserver: ResizeObserver | undefined

/** 截图像素 ÷ CSS 像素。 */
const scale = computed(() => {
  const i = info.value
  return i ? { x: i.width / view.value.w, y: i.height / view.value.h } : { x: 1, y: 1 }
})
const pixels = computed(() => {
  const i = info.value
  return sel.value && i ? toPixels(sel.value, scale.value.x, scale.value.y, { w: i.width, h: i.height }) : null
})
const barPos = computed(() => (sel.value ? toolbarAt(sel.value, barSize.value, view.value) : { x: 0, y: 0 }))
const hint = computed(() => {
  if (!sel.value) return '拖动框选要截取的区域 · Esc 取消'
  return info.value?.target ? '拖动调整区域 · 双击或按 Enter 发送 · Esc 取消' : '拖动调整区域 · Esc 取消'
})

const px = (n: number): string => `${n}px`
function handleStyle(r: Rect, h: Handle): Record<string, string> {
  const p = handlePoint(r, h)
  return { left: px(p.x - r.x - 4), top: px(p.y - r.y - 4) }
}

// 工具条的位置取决于它自己的大小（“发送到”后面的会话名长短不一）
watch(bar, (el) => {
  barObserver?.disconnect()
  if (!el) return
  barObserver = new ResizeObserver(() => {
    if (el.offsetWidth !== barSize.value.w || el.offsetHeight !== barSize.value.h) barSize.value = { w: el.offsetWidth, h: el.offsetHeight }
  })
  barObserver.observe(el)
})

const clamp = (v: number, lo: number, hi: number): number => Math.min(Math.max(v, lo), hi)
/** 标注不画出选区。 */
const clampIn = (r: Rect, x: number, y: number): Point => ({ x: clamp(x, r.x, r.x + r.w), y: clamp(y, r.y, r.y + r.h) })

/** 标注颜色、文字底色和字体取浅色外观的值（与截出的图一致）。 */
function readPalette(): Palette {
  const probe = document.createElement('i')
  probe.dataset.theme = 'light'
  probe.hidden = true
  document.body.append(probe)
  const css = getComputedStyle(probe)
  const v = (token: string): string => css.getPropertyValue(token).trim()
  const colors = Object.fromEntries(COLORS.map((c) => [c.key, v(c.token)])) as Record<ColorKey, string>
  const p = { colors, sheet: v('--sheet'), font: v('--f') || 'sans-serif' }
  probe.remove()
  return p
}

function redraw(): void {
  const ctx = ink.value?.getContext('2d')
  if (!ctx || !palette) return
  drawMarks(ctx, draft ? [...marks.value, draft] : marks.value, scale.value.x, scale.value.y, palette)
}

function addMark(m: Mark): void {
  marks.value = [...marks.value, m]
  redraw()
}

/** 撤销：正在输入的文字先放弃，否则去掉最后一个标注。 */
function undo(): void {
  if (editing.value) editing.value = null
  else if (marks.value.length) {
    marks.value = marks.value.slice(0, -1)
    redraw()
  }
}

function pick(t: Tool): void {
  tool.value = tool.value === t ? '' : t
}

/** 马赛克：笔刷从 a 拖到 b 经过的格子取截图的平均色。 */
function paint(a: Point, b: Point): void {
  const m = draft
  const i = info.value
  if (m?.kind !== 'mosaic' || !frame || !i) return
  const { x: kx, y: ky } = scale.value
  const radius = (BRUSHES[brush.value] / 2) * kx
  for (const [ci, cj] of cellsAlong({ x: a.x * kx, y: a.y * ky }, { x: b.x * kx, y: b.y * ky }, radius, m.cell)) {
    const key = cellKey(ci, cj)
    if (!m.cells.has(key)) m.cells.set(key, cellColor(frame, i.width, i.height, ci, cj, m.cell))
  }
}

function startMark(p: Point): void {
  if (!palette || !tool.value) return
  const c = palette.colors[color.value]
  if (tool.value === 'rect') draft = { kind: 'rect', x: p.x, y: p.y, w: 0, h: 0, color: c, width: LINE_WIDTHS[width.value] }
  else if (tool.value === 'arrow') draft = { kind: 'arrow', from: p, to: p, color: c, width: LINE_WIDTHS[width.value] }
  else if (tool.value === 'mosaic') {
    draft = { kind: 'mosaic', cell: Math.max(2, Math.round(MOSAIC_CELL * scale.value.x)), cells: new Map() }
    paint(p, p)
  }
  drag = { kind: 'mark', origin: p, last: p }
  redraw()
}

function extendMark(d: Extract<Drag, { kind: 'mark' }>, p: Point): void {
  const m = draft
  if (m?.kind === 'rect') draft = { ...m, ...fromPoints(d.origin.x, d.origin.y, p.x, p.y, view.value) }
  else if (m?.kind === 'arrow') draft = { ...m, to: p }
  else paint(d.last, p)
  d.last = p
  redraw()
}

/** 松开：太小的矩形、箭头当作误点不要。 */
function endMark(): void {
  const m = draft
  draft = null
  if (!m) return
  const keep =
    m.kind === 'rect'
      ? m.w >= MIN_SIZE && m.h >= MIN_SIZE
      : m.kind === 'arrow'
        ? Math.hypot(m.to.x - m.from.x, m.to.y - m.from.y) >= MIN_SIZE
        : m.kind !== 'mosaic' || m.cells.size > 0
  if (keep) addMark(m)
  else redraw()
}

/** 文字输入框的宽度：与画到截图上的一样量（粗体、左右留白）。 */
function textWidth(t: Editing): number {
  const ctx = ink.value?.getContext('2d')
  if (!ctx || !palette) return 0
  ctx.font = `700 ${t.size}px ${palette.font}`
  return Math.ceil(ctx.measureText(t.text).width) + TEXT_PAD * 2 + 2
}

/** 文字工具：点一下在那里输入（在 click 里开始，免得按下鼠标时输入框又失去焦点）。 */
function onClick(e: MouseEvent): void {
  const r = sel.value
  if (tool.value !== 'text' || !r || !palette || !inside(r, e.clientX, e.clientY)) return
  if ((e.target as HTMLElement).dataset.handle) return
  const s = FONT_SIZES[size.value]
  const lh = lineHeight(s)
  editing.value = {
    id: ++editSeq,
    x: clamp(e.clientX - TEXT_PAD, r.x, Math.max(r.x, r.x + r.w - TEXT_PAD * 2)),
    y: clamp(e.clientY - lh / 2, r.y, Math.max(r.y, r.y + r.h - lh)),
    text: '',
    color: palette.colors[color.value],
    size: s,
  }
  void nextTick(() => textInput.value?.focus())
}

function commitText(id: number): void {
  const t = editing.value
  if (!t || t.id !== id) return
  editing.value = null
  const text = t.text.trim()
  if (text) addMark({ kind: 'text', x: t.x, y: t.y, text, color: t.color, size: t.size })
}

function onTextBlur(e: FocusEvent): void {
  commitText(Number((e.target as HTMLElement).dataset.id))
}

/** 输入文字时回车完成、Esc 放弃这段文字（不结束截图）。 */
function onTextKey(e: KeyboardEvent): void {
  e.stopPropagation()
  if (e.key === 'Enter' && !e.isComposing) {
    e.preventDefault()
    commitText(Number((e.target as HTMLElement).dataset.id))
  } else if (e.key === 'Escape') editing.value = null
}

function onDown(e: PointerEvent): void {
  if (e.button !== 0 || busy.value || !info.value) return
  const handle = (e.target as HTMLElement).dataset.handle as Handle | undefined
  const r = sel.value
  const [x, y] = [e.clientX, e.clientY]
  if (r && handle) drag = { kind: 'resize', handle, x0: x, y0: y, start: r }
  else if (r && tool.value && inside(r, x, y)) {
    if (tool.value === 'text') return
    startMark(clampIn(r, x, y))
  } else if (r && inside(r, x, y)) drag = { kind: 'move', x0: x, y0: y, start: r }
  else if (marks.value.length) return
  else {
    drag = { kind: 'create', x0: x, y0: y, start: { x, y, w: 0, h: 0 } }
    sel.value = null
    void invoke('capture_claim').catch(() => undefined)
  }
  if (!drag) return
  dragging.value = drag.kind !== 'mark'
  ;(e.currentTarget as HTMLElement).setPointerCapture(e.pointerId)
}

function onMove(e: PointerEvent): void {
  const d = drag
  if (!d) return
  if (d.kind === 'mark') {
    if (sel.value) extendMark(d, clampIn(sel.value, e.clientX, e.clientY))
    return
  }
  const [dx, dy] = [e.clientX - d.x0, e.clientY - d.y0]
  if (d.kind === 'resize') sel.value = resize(d.start, d.handle, dx, dy, view.value)
  else if (d.kind === 'move') sel.value = move(d.start, dx, dy, view.value)
  else sel.value = fromPoints(d.x0, d.y0, e.clientX, e.clientY, view.value)
}

function onUp(): void {
  const d = drag
  if (!d) return
  drag = null
  dragging.value = false
  if (d.kind === 'mark') endMark()
  else if (sel.value && (sel.value.w < MIN_SIZE || sel.value.h < MIN_SIZE)) sel.value = null
}

function onDblClick(e: MouseEvent): void {
  if (sel.value && inside(sel.value, e.clientX, e.clientY)) void send()
}

function onKey(e: KeyboardEvent): void {
  if (editing.value) return
  if (e.key === 'Escape') cancel()
  else if (e.key === 'Enter' && !drag) void send()
  else if (e.ctrlKey && !e.altKey && e.code === 'KeyZ') {
    e.preventDefault()
    if (!drag) undo()
  }
}

/** 截图结果：选区里的原始像素（物理像素，不缩放）加上标注，PNG。 */
function render(): Promise<Blob> {
  const r = pixels.value
  const src = shot.value
  if (!r || !src) return Promise.reject(new Error('请先框选要截取的区域'))
  const out = document.createElement('canvas')
  out.width = r.w
  out.height = r.h
  const ctx = out.getContext('2d')
  ctx?.drawImage(src, r.x, r.y, r.w, r.h, 0, 0, r.w, r.h)
  if (ink.value && marks.value.length) ctx?.drawImage(ink.value, r.x, r.y, r.w, r.h, 0, 0, r.w, r.h)
  return new Promise((ok, fail) => out.toBlob((b) => (b ? ok(b) : fail(new Error('生成图片失败，请重试'))), 'image/png'))
}

async function put(): Promise<void> {
  const blob = await render()
  await invoke('capture_put', new Uint8Array(await blob.arrayBuffer()))
}

/** 执行一个操作；出错时提示并允许再试。 */
async function run(action: () => Promise<void>): Promise<void> {
  if (busy.value || !sel.value) return
  busy.value = true
  try {
    await action()
  } catch (e) {
    busy.value = false
    notice.value = { text: e instanceof Error && e.message ? e.message : '操作失败，请重试', ok: false }
  }
}

/** 成功提示停留 1 秒后结束截图（待确认）。 */
function finish(text: string): void {
  notice.value = { text, ok: true }
  setTimeout(cancel, 1000)
}

function send(): Promise<void> {
  if (!info.value?.target) return Promise.resolve()
  return run(async () => {
    await put()
    await invoke('capture_send')
  })
}

function save(): Promise<void> {
  return run(async () => {
    await put()
    const dir = prefs.saveDir || (await invoke<string>('default_save_dir'))
    const path = await invoke<string>('capture_save', { dir, name: shotName(new Date()) })
    finish(`已保存到 ${path}`)
  })
}

function copy(): Promise<void> {
  return run(async () => {
    // 写剪贴板要在点击里直接调用，图片内容用 Promise 交给 ClipboardItem
    await navigator.clipboard.write([new ClipboardItem({ 'image/png': render() })])
    finish('已复制到剪贴板，可以粘贴到任意会话')
  })
}

function cancel(): void {
  void invoke('capture_close').catch(() => window.close())
}

function onResize(): void {
  view.value = { w: window.innerWidth, h: window.innerHeight }
}

onMounted(async () => {
  window.addEventListener('keydown', onKey)
  window.addEventListener('resize', onResize)
  try {
    unlisten = await listen<number>('capture://claim', (i) => {
      if (i === index) return
      // 在另一块显示器上重新框选：这里的选区和标注都不要了
      sel.value = null
      drag = null
      draft = null
      dragging.value = false
      editing.value = null
      marks.value = []
      redraw()
    })
    const i = await invoke<FrameInfo>('capture_info')
    const buf = await invoke<ArrayBuffer>('capture_frame')
    const canvas = shot.value
    if (!canvas || !ink.value) return
    const data = new Uint8ClampedArray(buf)
    frame = data
    canvas.width = ink.value.width = i.width
    canvas.height = ink.value.height = i.height
    canvas.getContext('2d')?.putImageData(new ImageData(data, i.width, i.height), 0, 0)
    palette = readPalette()
    info.value = i
    await new Promise(requestAnimationFrame)
    await invoke('capture_ready')
  } catch {
    cancel()
  }
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKey)
  window.removeEventListener('resize', onResize)
  barObserver?.disconnect()
  unlisten?.()
})
</script>

<template>
  <!-- 遮罩上不弹 WebView 自己的右键菜单（后退、刷新、检查） -->
  <div
    class="cap"
    @contextmenu.prevent
  >
    <canvas
      ref="shot"
      class="shot"
    />
    <canvas
      ref="ink"
      class="shot"
    />
    <div
      class="stage"
      @pointerdown="onDown"
      @pointermove="onMove"
      @pointerup="onUp"
      @pointercancel="onUp"
      @click="onClick"
      @dblclick="onDblClick"
    >
      <div
        v-if="!sel"
        class="dim"
      />
      <div
        v-else
        class="selb"
        :class="tool && `tool-${tool}`"
        :style="{ left: px(sel.x), top: px(sel.y), width: px(sel.w), height: px(sel.h) }"
      >
        <i
          v-for="h in HANDLES"
          :key="h"
          class="hd"
          :class="`hd-${h}`"
          :data-handle="h"
          :style="handleStyle(sel, h)"
        />
        <span
          v-if="pixels"
          class="tip szl num"
          :class="{ in: sel.y < 32 }"
        >{{ pixels.w }} × {{ pixels.h }}</span>
      </div>
    </div>

    <input
      v-if="editing"
      :key="editing.id"
      ref="textInput"
      v-model="editing.text"
      class="ted"
      :data-id="editing.id"
      :style="{
        left: px(editing.x),
        top: px(editing.y),
        width: px(textWidth(editing)),
        height: px(lineHeight(editing.size)),
        color: editing.color,
        fontSize: px(editing.size),
        background: palette?.sheet,
      }"
      maxlength="200"
      aria-label="标注文字"
      @keydown="onTextKey"
      @blur="onTextBlur"
    >

    <div
      v-if="sel && !dragging"
      ref="bar"
      class="cbar"
      :style="{ left: px(barPos.x), top: px(barPos.y), visibility: barSize.w ? 'visible' : 'hidden' }"
    >
      <div
        class="ctb"
        role="toolbar"
        aria-label="截图工具"
      >
        <button
          v-for="t in TOOLS"
          :key="t.tool"
          type="button"
          class="tbt"
          :aria-label="t.name"
          :aria-pressed="tool === t.tool"
          :disabled="busy"
          @click="pick(t.tool)"
        >
          <ImIcon
            :name="TOOL_ICONS[t.tool]"
            :size="18"
          />
        </button>
        <button
          type="button"
          class="tbt"
          aria-label="撤销"
          :disabled="busy || (!marks.length && !editing)"
          @click="undo"
        >
          <ImIcon
            name="mark-undo"
            :size="18"
          />
        </button>
        <span
          class="vd"
          aria-hidden="true"
        />
        <button
          type="button"
          class="btn btn-g"
          :disabled="busy"
          @click="save"
        >
          <ImIcon
            name="download"
            :size="16"
          />保存
        </button>
        <button
          type="button"
          class="btn btn-g"
          :disabled="busy"
          @click="copy"
        >
          <ImIcon
            name="copy"
            :size="16"
          />复制
        </button>
        <button
          type="button"
          class="btn btn-g cx"
          @click="cancel"
        >
          <ImIcon
            name="cancel"
            :size="16"
          />取消
        </button>
        <button
          v-if="info?.target"
          type="button"
          class="btn btn-p"
          :disabled="busy"
          @click="send"
        >
          <ImIcon
            name="send"
            :size="16"
          /><span class="ell">发送到 {{ info.target }}</span>
        </button>
      </div>
      <CaptureProps
        v-if="tool"
        v-model:width="width"
        v-model:brush="brush"
        v-model:size="size"
        v-model:color="color"
        :tool="tool"
      />
    </div>

    <div
      class="hint"
      role="status"
    >
      {{ hint }}
    </div>
    <div
      v-if="notice"
      class="tst ctst"
      role="status"
    >
      <ImIcon
        :name="notice.ok ? 'check-circle' : 'info'"
        :size="16"
        :class="notice.ok ? 'tx-ok' : 'tx-bad'"
      />{{ notice.text }}
    </div>
  </div>
</template>

<style scoped>
/* 尺寸与颜色照原型 Screenshot；遮罩和工具条跟随客户端外观 */
.cap {
  position: fixed;
  inset: 0;
  overflow: hidden;
  user-select: none;
  background: var(--frame);
}
.shot {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
}
.stage {
  position: absolute;
  inset: 0;
  cursor: crosshair;
}
.dim {
  position: absolute;
  inset: 0;
  background: var(--scrim);
}
.selb {
  position: absolute;
  box-shadow: 0 0 0 1px var(--link), 0 0 0 100vmax var(--scrim);
  cursor: move;
}
.selb.tool-rect,
.selb.tool-arrow,
.selb.tool-mosaic {
  cursor: crosshair;
}
.selb.tool-text {
  cursor: text;
}
.hd {
  position: absolute;
  width: 8px;
  height: 8px;
  border: 1.5px solid var(--bl);
  background: var(--on-bl);
}
.hd-nw,
.hd-se {
  cursor: nwse-resize;
}
.hd-ne,
.hd-sw {
  cursor: nesw-resize;
}
.hd-n,
.hd-s {
  cursor: ns-resize;
}
.hd-e,
.hd-w {
  cursor: ew-resize;
}
.szl {
  position: absolute;
  left: -1px;
  top: -32px;
  pointer-events: none;
}
.szl.in {
  left: 4px;
  top: 4px;
}
.cbar {
  position: absolute;
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 8px;
}
.ctb {
  height: 48px;
  padding: 0 6px;
  gap: 2px;
  border-radius: var(--r-card);
  background: var(--ovl);
  box-shadow: 0 0 0 1px var(--ovl-ln), var(--e3);
  display: flex;
  align-items: center;
}
.ctb .btn {
  height: 36px;
}
.tbt {
  width: 36px;
  height: 36px;
  padding: 0;
  border: 0;
  border-radius: var(--r-ctl);
  background: none;
  color: var(--ink2);
  display: flex;
  align-items: center;
  justify-content: center;
}
.tbt:not([aria-pressed='true'], :disabled):hover {
  background: var(--hv);
}
.tbt[aria-pressed='true'] {
  background: var(--bl-bg);
  color: var(--link);
}
.tbt:disabled {
  color: var(--ink4);
}
.vd {
  flex: none;
  width: 1px;
  height: 24px;
  margin: 0 8px;
  background: var(--hl);
}
/* 正在输入的文字标注：与画到截图上的一样（原型 .ant），外加一圈表示正在编辑 */
.ted {
  position: absolute;
  padding: 0 6px;
  border: 0;
  border-radius: 4px;
  outline: 1px dashed var(--link);
  outline-offset: 2px;
  font-family: var(--f);
  font-weight: 700;
  line-height: inherit;
}
.ctb .btn-g {
  padding: 0 10px;
  color: var(--ink);
}
.ctb .btn-g svg {
  color: var(--ink2);
}
.ctb .cx,
.ctb .cx svg {
  color: var(--bad-tx);
}
.ctb .btn-p {
  max-width: 280px;
  margin-left: 6px;
}
.hint {
  position: absolute;
  top: 20px;
  left: 50%;
  transform: translateX(-50%);
  height: 36px;
  padding: 0 16px;
  border-radius: var(--r-pill);
  background: var(--tip);
  color: var(--on-tip);
  display: flex;
  align-items: center;
  font-size: 13px;
  line-height: 20px;
  white-space: nowrap;
  pointer-events: none;
}
.ctst {
  position: absolute;
  top: 68px;
  left: 50%;
  transform: translateX(-50%);
  pointer-events: none;
}
</style>
