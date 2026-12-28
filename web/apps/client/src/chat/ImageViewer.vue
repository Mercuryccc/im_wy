<script setup lang="ts">
/**
 * 看大图：盖住整个窗口，顶栏是文件名、第几张、适应窗口 / 原始大小、下载、关闭；左右切换本会话已加载的图片。
 * 先显示缩略图，原图（/preview/content）取回后替换。Esc 关闭，← → 切换，点图片在适应窗口和原始大小之间切换。
 * 原型没有画看大图（待确认），样式按原型 FilePreview 的顶栏做法。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch, watchEffect } from 'vue'
import { formatFileSize, type MessageFile } from '@im/core'
import ImIcon from '../components/ImIcon.vue'
import { imageEntry, loadImage } from '../im/images'
import { imageViewerOpen } from '../im/transfers'

const props = defineProps<{
  images: MessageFile[]
  start: number
}>()

const emit = defineEmits<{
  close: []
  download: [file: MessageFile]
}>()

const index = ref(Math.min(Math.max(0, props.start), Math.max(0, props.images.length - 1)))
const actual = ref(false)
const closeBtn = ref<HTMLButtonElement>()
let restoreFocus: HTMLElement | null = null

const file = computed(() => props.images[index.value])
const original = computed(() => (file.value ? imageEntry('original', file.value.id) : undefined))
const thumb = computed(() => (file.value ? imageEntry('thumb', file.value.id) : undefined))
const src = computed(() => (original.value?.status === 'ready' ? original.value.url : thumb.value?.status === 'ready' ? thumb.value.url : undefined))

watchEffect(() => {
  const f = file.value
  if (f?.id && !original.value) loadImage('original', f.id)
})

watch(index, () => (actual.value = false))

const note = computed(() => {
  switch (original.value?.status) {
    case 'failed':
      return '原图加载失败'
    case 'gone':
      return '图片已撤回或已过保留期'
    case 'missing':
      return '图片不存在或没有权限'
    default:
      return src.value ? '' : '图片加载中…'
  }
})

function go(delta: number): void {
  const next = index.value + delta
  if (next >= 0 && next < props.images.length) index.value = next
}

function onKey(e: KeyboardEvent): void {
  if (e.key === 'Escape') {
    e.preventDefault()
    e.stopPropagation()
    emit('close')
  } else if (e.key === 'ArrowLeft') {
    e.preventDefault()
    go(-1)
  } else if (e.key === 'ArrowRight') {
    e.preventDefault()
    go(1)
  }
}

onMounted(() => {
  imageViewerOpen.value = true
  restoreFocus = document.activeElement as HTMLElement | null
  document.addEventListener('keydown', onKey, true)
  void nextTick(() => closeBtn.value?.focus())
})

onBeforeUnmount(() => {
  imageViewerOpen.value = false
  document.removeEventListener('keydown', onKey, true)
  restoreFocus?.focus?.()
})
</script>

<template>
  <Teleport to="body">
    <div
      v-if="file"
      class="iv"
      role="dialog"
      aria-modal="true"
      :aria-label="`查看图片 ${file.name}`"
    >
      <header class="ivh">
        <span class="ivt">
          <b class="ell">{{ file.name || '图片' }}</b>
          <span class="num">{{ [formatFileSize(file.size), images.length > 1 ? `${index + 1} / ${images.length}` : ''].filter(Boolean).join(' · ') }}</span>
        </span>
        <button
          type="button"
          class="ivb"
          :aria-label="actual ? '适应窗口' : '原始大小'"
          :title="actual ? '适应窗口' : '原始大小'"
          :disabled="!src"
          @click="actual = !actual"
        >
          <ImIcon
            :name="actual ? 'zoom-out' : 'zoom-in'"
            :size="20"
          />
        </button>
        <button
          type="button"
          class="ivb"
          aria-label="下载"
          title="下载"
          @click="emit('download', file)"
        >
          <ImIcon
            name="download"
            :size="20"
          />
        </button>
        <button
          ref="closeBtn"
          type="button"
          class="ivb"
          aria-label="关闭"
          title="关闭（Esc）"
          @click="emit('close')"
        >
          <ImIcon
            name="close"
            :size="20"
          />
        </button>
      </header>

      <div
        class="stage"
        :class="{ actual }"
        @click.self="emit('close')"
      >
        <img
          v-if="src"
          :src="src"
          :alt="file.name || '图片'"
          draggable="false"
          @click="actual = !actual"
        >
        <p
          v-if="note"
          class="ivn"
        >
          {{ note }}
          <button
            v-if="original?.status === 'failed'"
            type="button"
            class="btn btn-sm"
            @click="loadImage('original', file.id, true)"
          >
            重试
          </button>
        </p>
      </div>

      <button
        v-if="index > 0"
        type="button"
        class="ivb nav prev"
        aria-label="上一张"
        title="上一张（←）"
        @click="go(-1)"
      >
        <ImIcon
          name="chevron-left"
          :size="24"
        />
      </button>
      <button
        v-if="index < images.length - 1"
        type="button"
        class="ivb nav next"
        aria-label="下一张"
        title="下一张（→）"
        @click="go(1)"
      >
        <ImIcon
          name="chevron-right"
          :size="24"
        />
      </button>
    </div>
  </Teleport>
</template>

<style scoped>
.iv {
  position: fixed;
  inset: 0;
  z-index: 100;
  display: flex;
  flex-direction: column;
  background: var(--tip);
  color: var(--on-tip);
}
.ivh {
  flex: 0 0 56px;
  padding: 0 12px 0 24px;
  display: flex;
  align-items: center;
  gap: 4px;
}
.ivt {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.ivt b {
  font-size: 14px;
  line-height: 22px;
  font-weight: 500;
}
.ivt span {
  font-size: 12px;
  line-height: 18px;
  opacity: 0.72;
}
.ivb {
  width: 40px;
  height: 40px;
  padding: 0;
  border: 0;
  border-radius: var(--r-ctl);
  background: none;
  color: inherit;
  display: inline-flex;
  align-items: center;
  justify-content: center;
}
.ivb:hover:not(:disabled) {
  background: color-mix(in srgb, var(--on-tip) 14%, transparent);
}
.ivb:disabled {
  opacity: 0.4;
}
.stage {
  flex: 1;
  min-height: 0;
  padding: 0 72px 32px;
  display: flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
}
.stage img {
  max-width: 100%;
  max-height: 100%;
  object-fit: contain;
  cursor: zoom-in;
  user-select: none;
}
/* 原始大小：可以滚动查看 */
.stage.actual {
  overflow: auto;
  align-items: flex-start;
  justify-content: flex-start;
}
.stage.actual img {
  max-width: none;
  max-height: none;
  margin: auto;
  cursor: zoom-out;
}
.ivn {
  margin: 0;
  display: flex;
  align-items: center;
  gap: 12px;
  font-size: 14px;
  line-height: 22px;
}
.nav {
  position: absolute;
  top: 50%;
  width: 48px;
  height: 48px;
  transform: translateY(-50%);
  border-radius: var(--r-pill);
  background: color-mix(in srgb, var(--on-tip) 10%, transparent);
}
.prev {
  left: 12px;
}
.next {
  right: 12px;
}
</style>
