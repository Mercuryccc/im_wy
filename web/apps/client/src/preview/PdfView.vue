<script setup lang="ts">
/**
 * PDF 查看：左边缩略图，右边连续滚动的页面（原型 FilePreview）。
 * 只画看得到的几页，滚走的页马上释放；每页的实际大小画到时才知道，先按第一页的大小占位。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import ImIcon from '../components/ImIcon.vue'
import PdfPage from './PdfPage.vue'
import { layout, pageAt, pagesIn, type Size } from './layout'
import { CSS_UNITS, destPage, openPdf, problemOf, type OpenedPdf, type PDFDocumentProxy } from './pdf'
import { jump, pdfFailed, type PdfSource } from './state'

const props = defineProps<{
  src: PdfSource
  /** 由 Office 转换来的。 */
  converted: boolean
  /** 缩放比例（百分数）；undefined 是适应宽度。 */
  zoom?: number
}>()
/** fit：适应宽度时的比例；page：正在看第几页、一共几页。 */
const emit = defineEmits<{ fit: [percent: number]; page: [n: number, total: number] }>()

const GAP = 16
const PAD = 24
const NOTE = 44
const THUMB = { width: 104, height: 147, row: 183 }

const doc = shallowRef<PDFDocumentProxy>()
const sizes = shallowRef<Size[]>([])
const scroller = ref<HTMLElement>()
const thumbs = ref<HTMLElement>()
const box = ref({ top: 0, width: 0, height: 0 })
const thumbBox = ref({ top: 0, height: 0 })

let opened: OpenedPdf | undefined
let gone = false

const fit = computed(() => {
  const w = sizes.value[0]?.width
  if (!w || !box.value.width) return 100
  return Math.min(100, Math.max(10, Math.floor(((box.value.width - PAD * 2) / (w * CSS_UNITS)) * 100)))
})
const scale = computed(() => ((props.zoom ?? fit.value) / 100) * CSS_UNITS)
const pages = computed(() => layout(sizes.value, scale.value, GAP, 20 + (props.converted ? NOTE : 0)))
const width = computed(() => sizes.value.reduce((m, s) => Math.max(m, s.width), 0) * scale.value)
const shown = computed(() => pagesIn(pages.value, box.value.top, box.value.height, box.value.height / 2))
const current = computed(() => {
  const l = pages.value
  // 滚到底时算最后一页，否则看窗口上方三分之一处是哪一页
  if (box.value.top + box.value.height >= l.total - 1) return Math.max(0, l.tops.length - 1)
  return pageAt(l, box.value.top + box.value.height / 3)
})
const shownThumbs = computed(() => {
  const from = Math.max(0, Math.floor(thumbBox.value.top / THUMB.row) - 1)
  const to = Math.min(sizes.value.length, Math.ceil((thumbBox.value.top + thumbBox.value.height) / THUMB.row) + 1)
  return Array.from({ length: Math.max(0, to - from) }, (_, i) => from + i)
})
const thumbScale = (s: Size) => Math.min(THUMB.width / s.width, THUMB.height / s.height)
const thumbSize = (s: Size) => ({ width: `${s.width * thumbScale(s)}px`, height: `${s.height * thumbScale(s)}px` })

watch(fit, (v) => emit('fit', v))
watch([current, doc], () => doc.value && emit('page', current.value + 1, sizes.value.length))

function measure(): void {
  const el = scroller.value
  if (el) box.value = { top: el.scrollTop, width: el.clientWidth, height: el.clientHeight }
  const t = thumbs.value
  if (t) thumbBox.value = { top: t.scrollTop, height: t.clientHeight }
}

/** 排布变化（缩放、窗口宽度、知道了某页的实际大小）前后，停在同一页的同一处。 */
let anchor: { page: number; share: number } | undefined
watch(
  pages,
  (_, old) => {
    const top = scroller.value?.scrollTop
    // 一次更新里可能变几回，以第一回之前的为准
    if (anchor || !top || !old.tops.length) return
    const page = pageAt(old, top)
    anchor = { page, share: (top - old.tops[page]!) / (old.heights[page] || 1) }
    void nextTick(() => {
      const at = anchor!
      anchor = undefined
      if (scroller.value) scroller.value.scrollTop = Math.round((pages.value.tops[at.page] ?? 0) + at.share * (pages.value.heights[at.page] ?? 0))
      measure()
    })
  },
  { flush: 'sync' },
)

// 页面比窗口宽时（放大，或夹着横向的页），左右也保持看着中间那一处；一开始在正中
watch(width, (now, old) => {
  const el = scroller.value
  if (!el) return
  const share = old > el.clientWidth ? (el.scrollLeft + el.clientWidth / 2) / old : 0.5
  void nextTick(() => (el.scrollLeft = now * share - el.clientWidth / 2))
})

function onSize(i: number, size: Size): void {
  const old = sizes.value[i]
  if (!old || (Math.abs(old.width - size.width) < 0.01 && Math.abs(old.height - size.height) < 0.01)) return
  sizes.value = sizes.value.map((s, k) => (k === i ? size : s))
}

function go(i: number): void {
  if (scroller.value) scroller.value.scrollTop = Math.max(0, (pages.value.tops[i] ?? 0) - 12)
}

/** 从出处打开时翻到那一页。 */
function land(): void {
  if (doc.value && jump.value) go(Math.min(jump.value.page, sizes.value.length) - 1)
}
watch(jump, land)

async function follow(dest: unknown): Promise<void> {
  const n = doc.value && (await destPage(doc.value, dest))
  if (n) go(n - 1)
}

// 正在看的那一页，缩略图也要看得到
watch(current, (i) => {
  const t = thumbs.value
  if (!t) return
  const top = i * THUMB.row
  if (top < t.scrollTop) t.scrollTop = top
  else if (top + THUMB.row + 32 > t.scrollTop + t.clientHeight) t.scrollTop = top + THUMB.row + 32 - t.clientHeight
})

const watcher = new ResizeObserver(measure)

onMounted(async () => {
  try {
    const pdf = await openPdf(props.src, (e) => !gone && pdfFailed('network', e))
    if (gone) return pdf.close()
    opened = pdf
    const first = (await pdf.doc.getPage(1)).getViewport({ scale: 1 })
    if (gone) return
    sizes.value = Array.from({ length: pdf.doc.numPages }, () => ({ width: first.width, height: first.height }))
    doc.value = pdf.doc
    await nextTick()
    if (scroller.value) watcher.observe(scroller.value)
    measure()
    emit('fit', fit.value)
    await nextTick() // 按窗口宽度排好以后
    land()
    // 焦点在返回按钮或页面上时才移过来：正在面板、弹窗里打字的不打断
    if (!document.activeElement?.closest('input, textarea, .ask, .mdl')) scroller.value?.focus({ preventScroll: true })
  } catch (e) {
    if (!gone) pdfFailed(problemOf(e), e)
  }
})
onBeforeUnmount(() => {
  gone = true
  watcher.disconnect()
  opened?.close()
})
</script>

<template>
  <div
    v-if="!doc"
    class="cvs wait"
    role="status"
  >
    正在打开…
  </div>
  <div
    v-else
    class="fpb"
  >
    <nav
      ref="thumbs"
      class="thn"
      aria-label="页面缩略图"
      @scroll.passive="measure"
    >
      <div :style="{ height: `${sizes.length * THUMB.row - 4}px` }">
        <button
          v-for="i in shownThumbs"
          :key="i"
          type="button"
          class="th"
          :style="{ top: `${16 + i * THUMB.row}px` }"
          :aria-current="i === current ? 'page' : undefined"
          :aria-label="`第 ${i + 1} 页`"
          @click="go(i)"
        >
          <span class="thp">
            <span :style="thumbSize(sizes[i]!)">
              <PdfPage
                :doc="doc"
                :n="i + 1"
                :scale="thumbScale(sizes[i]!)"
                thumb
                @size="onSize(i, $event)"
              />
            </span>
          </span>
          <span class="num">{{ i + 1 }}</span>
        </button>
      </div>
    </nav>
    <div
      ref="scroller"
      class="cvs"
      tabindex="0"
      aria-label="文件内容"
      @scroll.passive="measure"
    >
      <div
        class="all"
        :style="{ height: `${pages.total}px`, width: `${width}px` }"
      >
        <span
          v-if="converted"
          class="cvn"
        ><ImIcon
          name="info"
          :size="14"
        />Office 文档由服务器转换为 PDF 显示，原文件不下载到本机</span>
        <article
          v-for="i in shown"
          :key="i"
          class="pg"
          :aria-label="`第 ${i + 1} 页`"
          :style="{ top: `${pages.tops[i]}px`, height: `${pages.heights[i]}px`, width: `${sizes[i]!.width * scale}px` }"
        >
          <PdfPage
            :doc="doc"
            :n="i + 1"
            :scale="scale"
            @size="onSize(i, $event)"
            @dest="follow"
          />
        </article>
      </div>
    </div>
  </div>
</template>

<style scoped>
.fpb {
  flex: 1;
  min-height: 0;
  display: flex;
}
.thn {
  flex: 0 0 176px;
  min-height: 0;
  overflow-y: auto;
  padding-bottom: 32px;
  background: var(--side);
  border-right: 1px solid var(--hl);
}
.thn > div {
  position: relative;
}
.th {
  position: absolute;
  left: 50%;
  transform: translateX(-50%);
  padding: 4px 8px;
  border: 0;
  border-radius: var(--r-ctl);
  background: none;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  font: inherit;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.thp {
  width: 104px;
  height: 147px;
  display: flex;
  align-items: center;
  justify-content: center;
}
.thp > span {
  border-radius: 4px;
  box-shadow: 0 0 0 1px var(--card-ln), var(--e1);
}
.th:hover .thp > span {
  box-shadow: 0 0 0 1px var(--fld-hv);
}
.th[aria-current='page'] {
  color: var(--link);
  font-weight: 500;
}
.th[aria-current='page'] .thp > span {
  box-shadow: 0 0 0 2px var(--link);
}
.cvs {
  flex: 1;
  min-width: 0;
  min-height: 0;
  overflow: auto;
  /* 位置由上面的代码保持，不要浏览器再调一次 */
  overflow-anchor: none;
  background: var(--frame);
}
.cvs.wait {
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 14px;
  color: var(--ink3);
}
.all {
  position: relative;
  margin: 0 auto;
}
.cvn {
  position: absolute;
  top: 20px;
  left: 50%;
  transform: translateX(-50%);
  height: 28px;
  padding: 0 12px;
  border-radius: var(--r-pill);
  background: var(--sheet);
  box-shadow: 0 0 0 1px var(--hl);
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  line-height: 18px;
  white-space: nowrap;
  color: var(--ink2);
}
.pg {
  position: absolute;
  left: 50%;
  transform: translateX(-50%);
  border-radius: 4px;
  box-shadow: 0 0 0 1px var(--card-ln), var(--e3);
}
</style>
