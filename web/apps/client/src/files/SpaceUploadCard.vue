<script setup lang="ts">
/** 上传进度卡片（原型 Files 的 .upl）：正在传、中断、传完登记失败。 */
import { computed } from 'vue'
import { fileBadge, formatFileSize, uploadView } from '@im/core'
import { pauseUpload, resumeUpload } from '../im/transfers'
import { discardUpload, fileUpload, type SpaceUpload } from './uploads'

const props = defineProps<{ upload: SpaceUpload }>()

const s = computed(() => props.upload.snapshot)
const v = computed(() => uploadView(s.value))
const badge = computed(() => fileBadge(s.value.name))
const text = computed(() => {
  if (props.upload.problem) return props.upload.problem
  if (s.value.phase === 'done') return '正在存进文件库…'
  return s.value.phase === 'uploading' ? `${v.value.text}，断网后可续传` : v.value.text
})
const bad = computed(() => props.upload.problem !== '' || s.value.phase === 'failed')

function act(): void {
  if (v.value.action === 'pause') pauseUpload(s.value.id)
  else resumeUpload(s.value.id)
}
</script>

<template>
  <section
    class="card upl"
    aria-label="上传进度"
  >
    <span
      class="ft"
      :class="badge.cls || 'oth'"
      aria-hidden="true"
    >{{ badge.label }}</span>
    <div class="upm">
      <div class="upt">
        <b
          class="ell"
          :title="s.name"
        >{{ s.name }}</b>
        <span
          class="num"
          :class="{ 'tx-bad': bad }"
        >{{ formatFileSize(s.size) || '0 B' }} · {{ text }}</span>
      </div>
      <div
        class="prog"
        :class="bad ? 's-bad' : v.tone"
        role="img"
        :aria-label="`已上传 ${v.percent}%`"
      >
        <i :style="{ width: `${v.percent}%` }" />
      </div>
    </div>
    <button
      v-if="upload.suggested"
      type="button"
      class="btn"
      @click="fileUpload(s.id, upload.suggested)"
    >
      存为“{{ upload.suggested }}”
    </button>
    <button
      v-else-if="upload.problem"
      type="button"
      class="btn"
      @click="fileUpload(s.id)"
    >
      重试
    </button>
    <button
      v-else-if="v.action"
      type="button"
      class="btn"
      @click="act"
    >
      {{ v.actionLabel }}
    </button>
    <button
      v-if="upload.problem || v.canCancel && s.phase !== 'done'"
      type="button"
      class="btn"
      @click="discardUpload(s.id)"
    >
      取消
    </button>
  </section>
</template>

<style scoped>
.upl {
  padding: 12px 16px;
  display: flex;
  align-items: center;
  gap: 12px;
}
.upl .btn {
  flex: none;
  max-width: 260px;
  overflow: hidden;
  text-overflow: ellipsis;
}
.upm {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.upt {
  display: flex;
  align-items: baseline;
  gap: 12px;
  font-size: 13px;
  line-height: 20px;
}
.upt b {
  min-width: 0;
  font-weight: 500;
}
.upt span {
  flex: none;
  font-size: 12px;
  color: var(--ink3);
}
.upt .tx-bad {
  color: var(--bad-tx);
}
</style>
