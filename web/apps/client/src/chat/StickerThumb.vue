<script setup lang="ts">
/**
 * 表情图片：表情面板里用缩略图，表情消息里用原图（动图照常播放，stickers.md）。
 * 带令牌取回后转成 blob 地址（im/images.ts）；取不到时显示占位。
 */
import { computed, watchEffect } from 'vue'
import ImIcon from '../components/ImIcon.vue'
import { imageEntry, loadImage } from '../im/images'

const props = withDefaults(defineProps<{ fileId: number; original?: boolean; alt?: string }>(), { original: false, alt: '表情' })

const kind = computed(() => (props.original ? 'original' : 'thumb'))
const entry = computed(() => (props.fileId ? imageEntry(kind.value, props.fileId) : undefined))

watchEffect(() => {
  if (props.fileId && !entry.value) loadImage(kind.value, props.fileId)
})
</script>

<template>
  <img
    v-if="entry?.status === 'ready' && entry.url"
    class="stk-img"
    :src="entry.url"
    :alt="alt"
    draggable="false"
  >
  <span
    v-else
    class="stk-ph"
    :title="entry?.status === 'gone' ? '表情已撤回或已过保留期' : entry?.status === 'missing' || entry?.status === 'failed' ? '表情加载失败' : undefined"
  >
    <ImIcon
      name="emoji"
      :size="20"
    />
  </span>
</template>

<style scoped>
.stk-img {
  display: block;
  width: 100%;
  height: 100%;
  object-fit: contain;
}
.stk-ph {
  width: 100%;
  height: 100%;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--ink4);
}
</style>
