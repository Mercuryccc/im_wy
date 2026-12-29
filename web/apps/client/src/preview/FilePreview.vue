<script setup lang="ts">
/**
 * 文件在线预览（原型 FilePreview）：盖住工作区，关掉后回到原来的位置。
 * 图片和 PDF 可以缩放；文本按纯文本显示；Office 文件由服务器转换成 PDF 再显示。
 * “问这份文件”由主界面放进 #tools（按钮）和 #ask（右侧面板）插槽。
 */
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { fileBadge, formatFileSize, plainName } from '@im/core'
import ImIcon from '../components/ImIcon.vue'
import SendDialog from '../files/SendDialog.vue'
import { spaceName } from '../files/space-names'
import { downloadFile } from '../im/transfers'
import { ScriptMissing } from './script'
import { closePreview, pdfFailed, reload, state, target } from './state'

/** PDF.js 比较大，打开 PDF 时才加载。 */
const PdfView = defineAsyncComponent(() =>
  import('./PdfView.vue').catch((e: unknown) => {
    pdfFailed('network', new ScriptMissing('PdfView', { cause: e }))
    throw e
  }),
)

function refresh(): void {
  location.reload()
}

const LEVELS = [10, 25, 50, 75, 100, 125, 150, 200, 300, 400]

const file = computed(() => target.value?.file)
const name = computed(() => plainName(file.value?.name ?? '文件'))
const badge = computed(() => fileBadge(file.value?.name, file.value?.mime))
const where = computed(() => (target.value?.space ? spaceName(target.value.space.id, target.value.space.name) : target.value?.info))
const line = computed(() => [where.value, file.value?.size === undefined ? '' : formatFileSize(file.value.size)].filter(Boolean).join(' · '))
const sending = ref(false)
const backBtn = ref<HTMLButtonElement>()
let restoreFocus: HTMLElement | null = null

// ---- 缩放：图片默认适应窗口、PDF 默认适应宽度，都不放大到超过 100% ----

const canvas = ref<HTMLElement>()
const natural = ref({ width: 0, height: 0 })
/** 缩放比例（百分数）；undefined 是适应窗口。 */
const zoom = ref<number>()
const fit = ref(100)

function measure(): void {
  const el = canvas.value
  if (!el || !natural.value.width) return
  const room = Math.min((el.clientWidth - 48) / natural.value.width, (el.clientHeight - 48) / natural.value.height)
  fit.value = Math.min(100, Math.max(1, Math.floor(room * 100)))
}

function onImage(e: Event): void {
  const img = e.target as HTMLImageElement
  natural.value = { width: img.naturalWidth, height: img.naturalHeight }
  measure()
}

// 窗口大小变了、右侧面板打开或收起，画布都会跟着变
const watcher = new ResizeObserver(measure)
watch(canvas, (el) => {
  watcher.disconnect()
  if (el) watcher.observe(el)
})

const percent = computed(() => zoom.value ?? fit.value)
const smaller = computed(() => LEVELS.filter((l) => l < percent.value).pop())
const larger = computed(() => LEVELS.find((l) => l > percent.value))

const pages = ref({ n: 0, total: 0 })

watch(() => file.value?.id, () => {
  zoom.value = undefined
  pages.value = { n: 0, total: 0 }
  natural.value = { width: 0, height: 0 }
  sending.value = false
})

function onKey(e: KeyboardEvent): void {
  // 输入法正在组字：Esc 是取消候选词
  if (e.key !== 'Escape' || sending.value || e.isComposing || e.keyCode === 229) return
  e.preventDefault()
  e.stopPropagation()
  closePreview()
}

onMounted(() => {
  restoreFocus = document.activeElement as HTMLElement | null
  document.addEventListener('keydown', onKey, true)
  void nextTick(() => backBtn.value?.focus())
})
onBeforeUnmount(() => {
  document.removeEventListener('keydown', onKey, true)
  watcher.disconnect()
  restoreFocus?.focus?.()
})

function download(): void {
  if (file.value) void downloadFile({ id: file.value.id, name: name.value, size: file.value.size ?? 0 })
}
</script>

<template>
  <div
    v-if="file"
    class="fpv"
    role="dialog"
    aria-label="文件预览"
  >
    <main class="pane fp">
      <header class="pnh">
        <button
          ref="backBtn"
          type="button"
          class="ib"
          aria-label="返回"
          title="返回"
          @click="closePreview"
        >
          <ImIcon
            name="arrow-left"
            :size="20"
          />
        </button>
        <span
          class="fi"
          :class="badge.cls || 'oth'"
          aria-hidden="true"
        >{{ badge.label }}</span>
        <div class="tt">
          <h2>
            <span
              class="ell"
              :title="name"
            >{{ name }}</span><span
              v-if="target?.version"
              class="tg num"
            >{{ target.version }}</span>
          </h2>
          <p
            class="num ell"
            :title="line"
          >
            {{ line }}
          </p>
        </div>
        <div class="act">
          <template v-if="state.at === 'image' || (state.at === 'pdf' && pages.total)">
            <div
              class="prd"
              role="group"
              aria-label="缩放"
            >
              <button
                type="button"
                class="ib"
                aria-label="缩小"
                :disabled="!smaller"
                @click="zoom = smaller"
              >
                <ImIcon
                  name="minus"
                  :size="16"
                />
              </button>
              <button
                type="button"
                class="zl num"
                :title="state.at === 'image' ? '适应窗口' : '适应宽度'"
                @click="zoom = undefined"
              >
                {{ percent }}%
              </button>
              <button
                type="button"
                class="ib"
                aria-label="放大"
                :disabled="!larger"
                @click="zoom = larger"
              >
                <ImIcon
                  name="plus"
                  :size="16"
                />
              </button>
            </div>
            <span
              v-if="state.at === 'pdf'"
              class="pgl num"
            >第 {{ pages.n }} 页 / 共 {{ pages.total }} 页</span>
            <span
              class="vl"
              aria-hidden="true"
            />
          </template>
          <slot name="tools" />
          <template v-if="state.at !== 'gone'">
            <button
              type="button"
              class="btn"
              @click="download"
            >
              <ImIcon
                name="download"
                :size="16"
              />下载
            </button>
            <button
              type="button"
              class="btn"
              @click="sending = true"
            >
              <ImIcon
                name="send-file"
                :size="16"
              />发到会话
            </button>
          </template>
          <button
            type="button"
            class="ib"
            aria-label="关闭预览"
            title="关闭"
            @click="closePreview"
          >
            <ImIcon
              name="close"
              :size="20"
            />
          </button>
        </div>
      </header>

      <div
        v-if="state.at === 'image'"
        ref="canvas"
        class="cvs"
      >
        <img
          :src="state.url"
          :alt="name"
          :style="natural.width ? { width: `${(natural.width * percent) / 100}px` } : { visibility: 'hidden' }"
          @load="onImage"
        >
      </div>
      <div
        v-else-if="state.at === 'text'"
        class="cvs txt"
        tabindex="0"
      >
        <span
          v-if="state.truncated"
          class="cvn"
        ><ImIcon
          name="info"
          :size="14"
        />文件较大，只显示前 1 MB，完整内容请下载查看</span>
        <pre>{{ state.text }}</pre>
      </div>
      <PdfView
        v-else-if="state.at === 'pdf'"
        :src="state.src"
        :converted="state.converted"
        :zoom="zoom"
        @fit="fit = $event"
        @page="(n, total) => (pages = { n, total })"
      />
      <div
        v-else
        class="cvs msg"
        role="status"
      >
        <div class="emp">
          <span class="empi"><ImIcon
            :name="state.at === 'gone' ? 'lock' : 'file'"
            :size="28"
          /></span>
          <template v-if="state.at === 'loading'">
            <b>正在打开…</b>
          </template>
          <template v-else-if="state.at === 'converting'">
            <b>{{ state.queued ? '正在排队等待转换' : '正在转换，请稍候' }}</b>
            <p>Office 文档由服务器转换为 PDF 显示，转换好后自动打开</p>
          </template>
          <template v-else-if="state.at === 'failed'">
            <b>{{ state.reason }}</b>
            <button
              type="button"
              class="btn"
              @click="reload"
            >
              重试
            </button>
          </template>
          <template v-else-if="state.at === 'stale'">
            <b>页面已更新，请刷新后再打开</b>
            <p>刷新会中断正在上传的文件</p>
            <button
              type="button"
              class="btn btn-p"
              @click="refresh"
            >
              刷新页面
            </button>
          </template>
          <b v-else-if="state.at === 'gone'">{{ state.reason }}</b>
          <template v-else>
            <b>{{ state.at === 'none' ? state.reason : '暂不支持预览' }}</b>
            <p>{{ (state.at === 'none' && state.tip) || '请下载查看' }}</p>
            <button
              type="button"
              class="btn btn-p"
              @click="download"
            >
              下载
            </button>
          </template>
        </div>
      </div>
    </main>
    <slot name="ask" />
    <SendDialog
      v-if="sending"
      :file="file"
      @close="sending = false"
    />
  </div>
</template>

<style scoped>
.fpv {
  position: absolute;
  inset: 0;
  z-index: 10;
  display: flex;
  background: var(--sheet);
}
.fp .pnh {
  padding-left: 16px;
}
/* 开着右侧面板时一行可能放不下：标题不到 160 就把按钮换到第二行 */
.fp .pnh {
  flex: none;
  min-height: 64px;
  padding-top: 8px;
  padding-bottom: 8px;
  flex-wrap: wrap;
  row-gap: 8px;
}
.fp .tt {
  min-width: 160px;
}
.pnh h2 {
  min-width: 0;
}
.pnh h2 .tg {
  font-weight: 500;
}
.act .btn svg {
  color: var(--ink2);
}
.zl {
  min-width: 48px;
  height: 28px;
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  color: inherit;
  text-align: center;
}
.pgl {
  padding: 0 4px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink2);
  white-space: nowrap;
}
.vl {
  width: 1px;
  height: 20px;
  margin: 0 4px;
  background: var(--hl);
}
.cvs {
  flex: 1;
  min-width: 0;
  min-height: 0;
  overflow: auto;
  padding: 24px;
  background: var(--frame);
  display: flex;
}
/* 放大到超出窗口时，两边都能滚动到 */
.cvs > img {
  flex: none;
  margin: auto;
  box-shadow: 0 0 0 1px var(--card-ln), var(--e3);
}
.cvs.msg {
  align-items: center;
  justify-content: center;
}
.cvs.txt {
  flex-direction: column;
  align-items: center;
  gap: 16px;
}
.cvn {
  flex: none;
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
  color: var(--ink2);
}
pre {
  flex: none;
  width: 100%;
  max-width: 960px;
  min-height: 100%;
  margin: 0;
  padding: 24px 32px;
  border-radius: 4px;
  background: var(--card);
  box-shadow: 0 0 0 1px var(--card-ln), var(--e3);
  color: var(--ink);
  font-family: inherit;
  font-size: 14px;
  line-height: 24px;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  tab-size: 4;
}
</style>
