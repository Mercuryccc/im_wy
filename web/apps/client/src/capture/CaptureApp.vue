<script setup lang="ts">
/**
 * 截图遮罩页（原型 Screenshot，「截图、标注与桌面端文件集成」）：每块显示器一个置顶的遮罩窗口，铺着截下的画面。
 *
 * - 拖动框选；拖拉伸点调整大小，拖选区内部移动；左上方显示截图的实际像素尺寸。
 * - 工具条在选区右下方：保存（文件默认保存位置下的“截图”文件夹）、复制、取消、发送到当前会话。
 *   没有可以发消息的当前会话时不显示“发送到”（待确认）。
 * - 双击选区或按 Enter 发送，Esc 取消（原型的操作提示）。
 * - 选区不跨显示器：在一块显示器上开始框选时，其他显示器上的选区清掉（Rust 广播 capture://claim）。
 * 坐标换算：截图是物理像素，页面是 CSS 像素，按“截图宽 ÷ 窗口宽”换算，缩放比例不同的显示器各自换算。
 */
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import ImIcon from '../components/ImIcon.vue'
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

function onDown(e: PointerEvent): void {
  if (e.button !== 0 || busy.value || !info.value) return
  const handle = (e.target as HTMLElement).dataset.handle as Handle | undefined
  const r = sel.value
  if (r && handle) drag = { kind: 'resize', handle, x0: e.clientX, y0: e.clientY, start: r }
  else if (r && inside(r, e.clientX, e.clientY)) drag = { kind: 'move', x0: e.clientX, y0: e.clientY, start: r }
  else {
    drag = { kind: 'create', x0: e.clientX, y0: e.clientY, start: { x: e.clientX, y: e.clientY, w: 0, h: 0 } }
    sel.value = null
    void invoke('capture_claim').catch(() => undefined)
  }
  dragging.value = true
  ;(e.currentTarget as HTMLElement).setPointerCapture(e.pointerId)
}

function onMove(e: PointerEvent): void {
  const d = drag
  if (!d) return
  const [dx, dy] = [e.clientX - d.x0, e.clientY - d.y0]
  if (d.kind === 'resize') sel.value = resize(d.start, d.handle, dx, dy, view.value)
  else if (d.kind === 'move') sel.value = move(d.start, dx, dy, view.value)
  else sel.value = fromPoints(d.x0, d.y0, e.clientX, e.clientY, view.value)
}

function onUp(): void {
  if (!drag) return
  drag = null
  dragging.value = false
  if (sel.value && (sel.value.w < MIN_SIZE || sel.value.h < MIN_SIZE)) sel.value = null
}

function onDblClick(e: MouseEvent): void {
  if (sel.value && inside(sel.value, e.clientX, e.clientY)) void send()
}

function onKey(e: KeyboardEvent): void {
  if (e.key === 'Escape') cancel()
  else if (e.key === 'Enter' && !dragging.value) void send()
}

/** 截图结果：选区里的原始像素（物理像素，不缩放），PNG。 */
function render(): Promise<Blob> {
  const r = pixels.value
  const src = shot.value
  if (!r || !src) return Promise.reject(new Error('请先框选要截取的区域'))
  const out = document.createElement('canvas')
  out.width = r.w
  out.height = r.h
  out.getContext('2d')?.drawImage(src, r.x, r.y, r.w, r.h, 0, 0, r.w, r.h)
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
      sel.value = null
      drag = null
      dragging.value = false
    })
    const i = await invoke<FrameInfo>('capture_info')
    const buf = await invoke<ArrayBuffer>('capture_frame')
    const canvas = shot.value
    if (!canvas) return
    canvas.width = i.width
    canvas.height = i.height
    canvas.getContext('2d')?.putImageData(new ImageData(new Uint8ClampedArray(buf), i.width, i.height), 0, 0)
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
    <div
      class="stage"
      @pointerdown="onDown"
      @pointermove="onMove"
      @pointerup="onUp"
      @pointercancel="onUp"
      @dblclick="onDblClick"
    >
      <div
        v-if="!sel"
        class="dim"
      />
      <div
        v-else
        class="selb"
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
