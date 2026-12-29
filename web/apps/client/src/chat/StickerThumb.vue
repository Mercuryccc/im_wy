<script setup lang="ts">
/**
 * 表情图片：表情面板里用缩略图，表情消息里用原图（动图照常播放，stickers.md）。
 * 带令牌取回后转成 blob 地址（im/images.ts）；取不到时显示占位。原图的边长太大时也先占位，点了才显示。
 */
import { computed, ref, watch, watchEffect } from 'vue'
import ImIcon from '../components/ImIcon.vue'
import { imageEntry, loadImage, stickerTooLarge } from '../im/images'

const props = withDefaults(defineProps<{ fileId: number; original?: boolean; alt?: string }>(), { original: false, alt: '表情' })

const kind = computed(() => (props.original ? 'original' : 'thumb'))
const entry = computed(() => (props.fileId ? imageEntry(kind.value, props.fileId) : undefined))

const shown = ref(false)
watch(() => props.fileId, () => (shown.value = false))
const large = computed(() => props.original && !shown.value && entry.value?.status === 'ready' && stickerTooLarge(entry.value))

watchEffect(() => {
  if (props.fileId && !entry.value) loadImage(kind.value, props.fileId)
})
</script>

<template>
  <button
    v-if="large"
    type="button"
    class="stk-ph big"
    @click="shown = true"
  >
    <ImIcon
      name="emoji"
      :size="20"
    />图片太大，点击显示
  </button>
  <img
    v-else-if="entry?.status === 'ready' && entry.url"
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
  color: var(--ink3);
}
.big {
  flex-direction: column;
  gap: 4px;
  padding: 0;
  border: 0;
  border-radius: var(--r-ctl-sm);
  background: var(--gs);
  font-size: 12px;
  cursor: pointer;
}
/* 消息里外层会裁掉超出的部分，焦点框画在里面 */
.big:focus-visible {
  outline-offset: -2px;
}
</style>
