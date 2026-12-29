<script setup lang="ts">
/**
 * 图片消息（原型 ChatActions 的 figure.card.pic）：卡片里显示缩略图，按原图比例缩进 360 × 360，点开看大图。
 * 缩略图还在生成时显示占位并稍后再取；取不到时说明原因，失败的可以重试。
 */
import { computed, watchEffect } from 'vue'
import { fitImage, type DirectReceiving, type MessageFile } from '@im/core'
import ImIcon from '../components/ImIcon.vue'
import { imageEntry, loadImage, localTooLarge } from '../im/images'

const props = defineProps<{
  file: MessageFile
  /** 直连收到、服务器上还没有的图片。 */
  direct?: { canReceive: boolean; refused?: true; receiving?: DirectReceiving }
}>()
const emit = defineEmits<{ open: []; receive: [] }>()

const size = computed(() => fitImage(props.file.width, props.file.height) ?? { width: 240, height: 160 })
const entry = computed(() => (props.file.id ? imageEntry('thumb', props.file.id) : undefined))

watchEffect(() => {
  // 缓存满了被丢掉后再显示时重新取
  if (props.file.id && !entry.value) loadImage('thumb', props.file.id)
})

/** 点开看大图照常。 */
const large = computed(() => entry.value?.status === 'ready' && localTooLarge(props.file.id, entry.value))

const note = computed(() => {
  if (!props.file.id) {
    const r = props.direct?.receiving
    if (r?.state === 'running') return `直连接收中 ${r.size ? Math.floor((r.received / r.size) * 100) : 0}%`
    if (r?.state === 'waiting') return '等待对方上线后接着接收'
    if (r?.error) return r.error
    if (props.direct?.refused) return '服务器没有存档，不能接收'
    return props.direct?.canReceive ? '图片还没有接收' : '图片还没有上传'
  }
  switch (entry.value?.status) {
    case 'pending':
      return '缩略图生成中…'
    case 'failed':
      return '图片加载失败'
    case 'gone':
      return '图片已撤回或已过保留期'
    case 'missing':
      return '图片不存在或没有权限'
    case 'ready':
      return large.value ? '图片太大，点击查看' : ''
    default:
      return '图片加载中…'
  }
})

/** 没在收、没收成的可以再收；还在等的点了就先收这一张。 */
const canReceive = computed(() => !props.file.id && !!props.direct?.canReceive && props.direct.receiving?.state !== 'running')

const canOpen = computed(() => !!props.file.id && entry.value?.status !== 'gone' && entry.value?.status !== 'missing')
</script>

<template>
  <figure class="card pic">
    <button
      type="button"
      class="shot"
      :style="{ width: `${size.width}px`, height: `${size.height}px` }"
      :disabled="!canOpen"
      :aria-label="`查看图片 ${file.name}`"
      @click="emit('open')"
    >
      <img
        v-if="entry?.status === 'ready' && entry.url && !large"
        :src="entry.url"
        :alt="file.name || '图片'"
        draggable="false"
      >
      <span
        v-else
        class="ph"
      >
        <ImIcon
          name="image"
          :size="24"
        />
        <span>{{ note }}</span>
      </span>
    </button>
    <button
      v-if="entry?.status === 'failed'"
      type="button"
      class="btn btn-t btn-sm retry"
      @click="loadImage('thumb', file.id, true)"
    >
      <ImIcon
        name="refresh"
        :size="14"
      />重试
    </button>
    <button
      v-if="canReceive"
      type="button"
      class="btn btn-t btn-sm retry"
      @click="emit('receive')"
    >
      <ImIcon
        name="download"
        :size="14"
      />{{ direct?.receiving?.state === 'failed' ? '重新接收' : '接收' }}
    </button>
  </figure>
</template>

<style scoped>
.pic {
  position: relative;
  margin: 0;
  padding: 12px;
  max-width: 384px;
}
.shot {
  display: block;
  max-width: 100%;
  padding: 0;
  border: 0;
  border-radius: var(--r-ctl-sm);
  background: var(--gs);
  overflow: hidden;
  cursor: zoom-in;
}
.shot:disabled {
  cursor: default;
}
.shot img {
  display: block;
  width: 100%;
  height: 100%;
  object-fit: cover;
}
.ph {
  width: 100%;
  height: 100%;
  padding: 8px;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 6px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
  text-align: center;
}
.retry {
  position: absolute;
  left: 50%;
  bottom: 20px;
  transform: translateX(-50%);
  gap: 4px;
}
</style>
