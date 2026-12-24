<script setup lang="ts">
/** PDF 的一页：出现时才画，离开就停下并释放画布。缩略图也用它，不带文字和链接。 */
import { onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { dpr } from '../components/dpr'
import { onExternalClick } from '../desktop/external'
import { pixelRatio, type Size } from './layout'
import { AnnotationMode, TextLayer, pageLinks, type PDFDocumentProxy, type PDFPageProxy, type PdfLink } from './pdf'

const props = defineProps<{ doc: PDFDocumentProxy; n: number; scale: number; thumb?: boolean }>()
const emit = defineEmits<{ size: [size: Size]; dest: [dest: unknown] }>()

/** 快速滚过去的页不画。 */
const WAIT_MS = 80

const holder = ref<HTMLElement>()
const textBox = ref<HTMLElement>()
const links = shallowRef<PdfLink[]>([])
const failed = ref(false)

let page: PDFPageProxy | undefined
let timer: ReturnType<typeof setTimeout> | undefined
let round = 0
let task: { cancel(): void; promise: Promise<unknown> } | undefined
let text: TextLayer | undefined

function stop(): void {
  round++
  clearTimeout(timer)
  task?.cancel()
  text?.cancel()
  task = text = undefined
}

function clear(canvas: Element | null | undefined): void {
  if (!(canvas instanceof HTMLCanvasElement)) return
  // 宽高设为 0，浏览器马上收回画布占的内存
  canvas.width = canvas.height = 0
  canvas.remove()
}

async function draw(): Promise<void> {
  const mine = ++round
  try {
    page ??= await props.doc.getPage(props.n)
    if (mine !== round) return
    const { width, height } = page.getViewport({ scale: 1 })
    emit('size', { width, height })
    const viewport = page.getViewport({ scale: props.scale })
    // 缩略图多画几倍再缩小，直接画那么小的字会糊成一片
    const ratio = props.thumb ? 4 : pixelRatio(viewport.width, viewport.height, dpr.value)
    const canvas = document.createElement('canvas')
    canvas.width = Math.max(1, Math.floor(viewport.width * ratio))
    canvas.height = Math.max(1, Math.floor(viewport.height * ratio))
    const current = page.render({ canvas, viewport, transform: [ratio, 0, 0, ratio, 0, 0], annotationMode: AnnotationMode.ENABLE })
    task = current
    try {
      await current.promise
    } catch (e) {
      clear(canvas)
      throw e
    }
    if (mine !== round || !holder.value) return clear(canvas)
    // 画好了再换，缩放时不闪白
    clear(holder.value.querySelector('canvas'))
    holder.value.prepend(canvas)
    failed.value = false
    if (props.thumb || !textBox.value) return
    textBox.value.replaceChildren()
    text = new TextLayer({ textContentSource: page.streamTextContent(), container: textBox.value, viewport })
    await text.render()
    if (mine === round && !links.value.length) links.value = await pageLinks(page)
  } catch {
    // 换了缩放、滚走了会取消，不算失败
    if (mine === round) failed.value = true
  }
}

function start(wait: number): void {
  stop()
  timer = setTimeout(() => void draw(), wait)
}

watch(() => props.scale, () => start(WAIT_MS))
watch(dpr, () => {
  if (!props.thumb) start(WAIT_MS)
})
onMounted(() => start(WAIT_MS))
onBeforeUnmount(() => {
  stop()
  clear(holder.value?.querySelector('canvas'))
  if (!props.thumb) page?.cleanup()
})
</script>

<template>
  <div
    ref="holder"
    class="pp"
    :style="{ '--total-scale-factor': scale }"
  >
    <template v-if="!thumb">
      <div
        ref="textBox"
        class="textLayer"
      />
      <template
        v-for="(l, i) in links"
        :key="i"
      >
        <a
          v-if="l.href"
          class="lk"
          :style="l.box"
          :href="l.href"
          :title="l.href"
          :aria-label="l.href"
          target="_blank"
          rel="noopener noreferrer"
          @click="onExternalClick($event, l.href)"
          @auxclick="onExternalClick($event, l.href)"
        />
        <button
          v-else
          type="button"
          class="lk"
          :style="l.box"
          aria-label="跳到文件里的位置"
          @click="emit('dest', l.dest)"
        />
      </template>
      <p
        v-if="failed"
        class="bad"
      >
        这一页显示不出来，请下载查看
      </p>
    </template>
  </div>
</template>

<style scoped>
.pp {
  position: relative;
  width: 100%;
  height: 100%;
  overflow: hidden;
  border-radius: inherit;
  background: var(--card);
}
.pp :deep(canvas) {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
}
.lk {
  position: absolute;
  z-index: 2;
  padding: 0;
  border: 0;
  background: none;
  cursor: pointer;
}
/* 盖在 PDF 链接上的按钮要和原文一样大，不撑大 */
.lk::after {
  content: none;
}
.bad {
  position: absolute;
  inset: 40% 0 auto;
  margin: 0;
  text-align: center;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
}
/* 盖在画面上的透明文字，用来选中和复制（写法照 pdf.js 的 pdf_viewer.css） */
.textLayer {
  --scale-round-x: 1px;
  --scale-round-y: 1px;
  --min-font-size: 1;
  --text-scale-factor: calc(var(--total-scale-factor) * var(--min-font-size));
  --min-font-size-inv: calc(1 / var(--min-font-size));
  position: absolute;
  inset: 0;
  z-index: 1;
  overflow: clip;
  line-height: 1;
  letter-spacing: normal;
  word-spacing: normal;
  text-align: initial;
  text-size-adjust: none;
  transform-origin: 0 0;
}
.textLayer :deep(span),
.textLayer :deep(br) {
  position: absolute;
  color: transparent;
  white-space: pre;
  cursor: text;
  transform-origin: 0 0;
  user-select: text;
}
.textLayer :deep(> :not(.markedContent)),
.textLayer :deep(.markedContent span:not(.markedContent)) {
  --font-height: 0;
  --scale-x: 1;
  --rotate: 0deg;
  font-size: calc(var(--text-scale-factor) * var(--font-height));
  transform: rotate(var(--rotate)) scaleX(var(--scale-x)) scale(var(--min-font-size-inv));
}
.textLayer :deep(::selection) {
  color: transparent;
  background: color-mix(in srgb, var(--link) 30%, transparent);
}
.textLayer :deep(.markedContent) {
  display: contents;
}
.textLayer[data-main-rotation='90'] {
  transform: rotate(90deg) translateY(-100%);
}
.textLayer[data-main-rotation='180'] {
  transform: rotate(180deg) translate(-100%, -100%);
}
.textLayer[data-main-rotation='270'] {
  transform: rotate(270deg) translateX(-100%);
}
</style>
