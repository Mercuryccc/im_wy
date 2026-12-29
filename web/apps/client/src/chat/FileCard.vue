<script setup lang="ts">
/**
 * 文件消息卡片（原型 FileTransfer 的 .card.xf，发出 / 收到通用）：图标 + 文件名 / 大小；底栏是状态和操作。
 * - 收到的：“未下载 · 预览 · 下载 · 存入文件库”；点了下载后显示“已开始下载”（浏览器自己管下载进度）；
 * - 桌面端下载中断时：“下载已中断”，在传输列表里继续；
 * - 桌面端下载到本机后：“已下载到本机 · 打开所在文件夹 · 存入文件库”（原型 FileTransfer）；
 * - 本人秒传发出的：“秒传完成（服务器已有相同文件）”；
 * - 降级期间发的文件还没补传（file.id 为 0）：“文件还没有上传”，不能下载。
 * 直连收发、服务器上还没有的（direct）：点“接收”后显示进度，收完可以打开所在文件夹。
 * 预览、存入文件库由后续交付项接入，这里抛事件。
 */
import { computed } from 'vue'
import { fileBadge, formatFileSize, type DirectReceiving, type MessageFile } from '@im/core'
import ImIcon from '../components/ImIcon.vue'

const props = defineProps<{
  file: MessageFile
  mine: boolean
  /** 本人秒传发出的（本次打开页面后发的才知道）。 */
  instant: boolean
  /** 本次打开页面后点过下载。 */
  downloaded: boolean
  /** 桌面端：下载停在中断。 */
  interrupted?: boolean
  /** 桌面端：已下载到本机（可以打开所在文件夹）。 */
  saved?: boolean
  /** 刚存进了哪个文件库空间。 */
  stored?: string
  /** 消息还在发送中（还没有服务端确认）。 */
  sending: boolean
  /** 直连收发的文件。 */
  direct?: { path?: string; sealed?: true; canReceive: boolean; refused?: true; receiving?: DirectReceiving }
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
const receiving = computed(() => (props.direct?.receiving?.state === 'running' ? props.direct.receiving : undefined))
const percent = computed(() => (receiving.value?.size ? Math.floor((receiving.value.received / receiving.value.size) * 100) : 0))
const status = computed(() => {
  if (missing.value && props.direct) {
    const r = props.direct.receiving
    if (r?.state === 'waiting') return '等待对方上线后接着接收'
    if (r?.state === 'failed') return r.error ?? '接收失败'
    if (props.direct.path) return props.mine ? '从本机直连发送' : '已接收到本机'
    if (props.direct.canReceive) return '未接收'
    if (props.direct.refused) return '服务器没有存档，不能接收'
  }
  if (missing.value) return '文件还没有上传'
  if (props.mine && props.instant) return '秒传完成（服务器已有相同文件）'
  if (props.saved) return '已下载到本机'
  if (props.interrupted) return '下载已中断'
  if (props.downloaded) return '已开始下载'
  return props.mine ? '已上传' : '未下载'
})
const ok = computed(() => !missing.value && ((props.mine && props.instant) || props.saved || (props.downloaded && !props.interrupted)))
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
        <span
          class="num ell"
          :title="stored && `已存入${stored}`"
        >{{ formatFileSize(file.size) }}{{ receiving ? ` · 直连接收中 ${percent}%` : '' }}{{ stored ? ` · 已存入${stored}` : '' }}</span>
      </span>
    </div>
    <div
      v-if="receiving"
      class="xfp"
    >
      <span
        class="prog"
        role="progressbar"
        aria-valuemin="0"
        aria-valuemax="100"
        :aria-valuenow="percent"
        :aria-label="`接收进度 ${percent}%`"
      ><i :style="{ width: `${percent}%` }" /></span>
      <span class="pc num">{{ formatFileSize(receiving.received) || '0 B' }} / {{ formatFileSize(file.size) }}</span>
    </div>
    <div
      v-else
      class="xff"
    >
      <span :class="{ ok }">
        <ImIcon
          v-if="ok"
          class="tx-ok"
          name="check-circle"
          :size="14"
        />
        <span class="ell">{{ status }}</span>
      </span>
      <button
        v-if="missing && direct?.path && !direct.sealed"
        type="button"
        class="btn btn-t btn-sm"
        @click="emit('reveal')"
      >
        <ImIcon
          name="folder"
          :size="14"
        />打开所在文件夹
      </button>
      <button
        v-else-if="missing && direct?.canReceive && direct.receiving?.state !== 'waiting'"
        type="button"
        class="btn btn-t btn-sm"
        @click="emit('download')"
      >
        <ImIcon
          name="download"
          :size="14"
        />{{ direct.receiving ? '重新接收' : '接收' }}
      </button>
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
