<script setup lang="ts">
/**
 * 文件消息卡片（原型 FileTransfer 的 .card.xf，发出 / 收到通用）：图标 + 文件名 / 大小；底栏是状态和操作。
 * - 收到的：“未下载 · 预览 · 下载 · 存入文件库”；点了下载后显示“已开始下载”（浏览器自己管下载进度）；
 * - 桌面端下载到本机后：“已下载到本机 · 打开所在文件夹 · 存入文件库”（原型 FileTransfer）；
 * - 本人秒传发出的：“秒传完成（服务器已有相同文件）”；
 * - 降级期间发的文件还没补传（file.id 为 0）：“文件还没有上传”，不能下载。
 * 预览、存入文件库由后续交付项接入，这里抛事件。
 */
import { computed } from 'vue'
import { fileBadge, formatFileSize, type MessageFile } from '@im/core'
import ImIcon from '../components/ImIcon.vue'

const props = defineProps<{
  file: MessageFile
  mine: boolean
  /** 本人秒传发出的（本次打开页面后发的才知道）。 */
  instant: boolean
  /** 本次打开页面后点过下载。 */
  downloaded: boolean
  /** 桌面端：已下载到本机（可以打开所在文件夹）。 */
  saved?: boolean
  /** 消息还在发送中（还没有服务端确认）。 */
  sending: boolean
}>()

const emit = defineEmits<{
  download: []
  preview: []
  store: []
  /** 桌面端：打开所在文件夹。 */
  reveal: []
}>()

const badge = computed(() => fileBadge(props.file.name, props.file.mime))
const missing = computed(() => props.file.id === 0)
const status = computed(() => {
  if (missing.value) return '文件还没有上传'
  if (props.mine && props.instant) return '秒传完成（服务器已有相同文件）'
  if (props.saved) return '已下载到本机'
  if (props.downloaded) return '已开始下载'
  return props.mine ? '已上传' : '未下载'
})
const ok = computed(() => !missing.value && ((props.mine && props.instant) || props.saved || props.downloaded))
</script>

<template>
  <div
    class="card xf fc"
    :aria-label="`文件 ${file.name}`"
  >
    <div class="xfh">
      <span
        class="fi"
        :class="badge.cls || 'oth'"
        aria-hidden="true"
      >{{ badge.label }}</span>
      <span class="fm">
        <b
          class="ell"
          :title="file.name"
        >{{ file.name || '文件' }}</b>
        <span class="num">{{ formatFileSize(file.size) }}</span>
      </span>
    </div>
    <div class="xff">
      <span :class="{ ok }">
        <ImIcon
          v-if="ok"
          class="tx-ok"
          name="check-circle"
          :size="14"
        />
        <span class="ell">{{ status }}</span>
      </span>
      <template v-if="!missing && !(mine && instant)">
        <button
          v-if="saved"
          type="button"
          class="btn btn-t btn-sm"
          @click="emit('reveal')"
        >
          <ImIcon
            name="folder"
            :size="14"
          />打开所在文件夹
        </button>
        <template v-else>
          <button
            type="button"
            class="btn btn-t btn-sm"
            :disabled="sending"
            @click="emit('preview')"
          >
            <ImIcon
              name="eye"
              :size="14"
            />预览
          </button>
          <button
            type="button"
            class="btn btn-t btn-sm"
            :disabled="sending"
            @click="emit('download')"
          >
            <ImIcon
              name="download"
              :size="14"
            />下载
          </button>
        </template>
        <button
          type="button"
          class="btn btn-t btn-sm"
          :disabled="sending"
          @click="emit('store')"
        >
          <ImIcon
            name="store"
            :size="14"
          />存入文件库
        </button>
      </template>
    </div>
  </div>
</template>

<style scoped>
.fc {
  text-align: left;
}
</style>
