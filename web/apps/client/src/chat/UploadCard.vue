<script setup lang="ts">
/**
 * 消息流末尾的上传卡片（原型 FileTransfer 的 .card.xf）：图标 + 文件名 / 大小；进度条 + 已传 / 总大小；
 * 底栏是状态文字和操作（暂停、继续、继续上传、重试、取消）。传完后卡片消失，换成发出的文件或图片消息。
 */
import { computed } from 'vue'
import { fileBadge, formatFileSize, uploadView, type UploadSnapshot } from '@im/core'
import ImIcon from '../components/ImIcon.vue'

const props = defineProps<{ snap: UploadSnapshot }>()

const emit = defineEmits<{
  pause: [id: string]
  resume: [id: string]
  cancel: [id: string]
}>()

const view = computed(() => uploadView(props.snap))
const badge = computed(() => fileBadge(props.snap.name))

function act(): void {
  if (view.value.action === 'pause') emit('pause', props.snap.id)
  else if (view.value.action) emit('resume', props.snap.id)
}
</script>

<template>
  <div
    class="card xf"
    :aria-label="`${snap.name} 上传`"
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
          :title="snap.name"
        >{{ snap.name }}</b>
        <span class="num">{{ formatFileSize(snap.size) }}</span>
      </span>
    </div>
    <div class="xfp">
      <div
        class="prog"
        :class="view.tone"
        role="progressbar"
        :aria-valuenow="view.percent"
        aria-valuemin="0"
        aria-valuemax="100"
        :aria-label="`已上传 ${view.percent}%`"
      >
        <i :style="{ width: `${view.percent}%` }" />
      </div>
      <span class="pc num">{{ view.amount }}</span>
    </div>
    <div class="xff">
      <span
        :class="{ wn: view.textTone === 'wn', bad: view.textTone === 'bad', ok: view.textTone === 'ok' }"
        role="status"
      >
        <ImIcon
          v-if="view.textTone === 'wn' || view.textTone === 'bad'"
          name="warn"
          :size="14"
        />
        <span class="ell num">{{ view.text }}</span>
      </span>
      <button
        v-if="view.action"
        type="button"
        class="btn btn-t btn-sm"
        @click="act"
      >
        <ImIcon
          :name="view.action === 'pause' ? 'pause' : 'play'"
          :size="14"
        />{{ view.actionLabel }}
      </button>
      <button
        v-if="view.canCancel"
        type="button"
        class="btn btn-t btn-sm"
        @click="emit('cancel', snap.id)"
      >
        <ImIcon
          name="close"
          :size="14"
        />取消
      </button>
    </div>
  </div>
</template>
