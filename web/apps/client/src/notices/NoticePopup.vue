<script setup lang="ts">
/**
 * 重要公告弹窗（原型 NoticeDetail“以接收人身份查看”）：点“我已阅读”后才关闭；没点的，下次打开客户端还会弹。
 * preview 是发布人看一眼接收人看到的样子，不记“已阅”。
 */
import { computed, onMounted, ref, watch } from 'vue'
import type { NoticeSummary } from '@im/protocol'
import ImIcon from '../components/ImIcon.vue'
import { fileTime } from '../files/rows'
import { go } from './route'
import { ack } from './state'

const props = defineProps<{
  notice: Pick<NoticeSummary, 'id' | 'title' | 'summary' | 'publish_dept' | 'published_at' | 'attachment_count'>
  /** 后面还有几条没点“已阅”的。 */
  more?: number
  preview?: boolean
}>()
const emit = defineEmits<{ close: [] }>()

const busy = ref(false)
const problem = ref('')
const button = ref<HTMLButtonElement>()
/** 摘要是正文的前 100 字，没写完的加省略号。 */
const text = computed(() => (props.notice.summary.length >= 100 ? `${props.notice.summary}……` : props.notice.summary))
const label = computed(() => (props.notice.attachment_count ? '查看全文和附件' : '查看全文'))

async function onAck(): Promise<void> {
  if (props.preview) return emit('close')
  busy.value = true
  problem.value = (await ack(props.notice.id)) ?? ''
  busy.value = false
}

function onOpen(): void {
  if (props.preview) emit('close')
  else go({ at: 'detail', id: props.notice.id })
}

watch(
  () => props.notice.id,
  () => (problem.value = ''),
)
onMounted(() => button.value?.focus())
</script>

<template>
  <div class="scrim cen npop">
    <div
      class="mdl rc"
      role="alertdialog"
      aria-modal="true"
      aria-labelledby="rc-h"
    >
      <div class="rch">
        <span class="st s-bad"><i />重要公告</span>
        <span class="num ell">{{ notice.publish_dept.name }} · {{ fileTime(notice.published_at) }}</span>
      </div>
      <div class="mdb">
        <h2 id="rc-h">
          {{ notice.title }}
        </h2>
        <p>{{ text }}</p>
        <div
          v-if="notice.attachment_count"
          class="rca"
        >
          <ImIcon
            name="file"
            :size="16"
          /><span class="num">附件 {{ notice.attachment_count }} 个</span>
        </div>
        <span
          v-if="problem"
          class="help errt"
          role="alert"
        >{{ problem }}</span>
      </div>
      <div class="mdf">
        <span class="rcn">点“我已阅读”后关闭，发布人会看到你已读<template v-if="more"> · 还有 {{ more }} 条</template></span>
        <button
          ref="button"
          type="button"
          class="btn"
          @click="onOpen"
        >
          {{ label }}
        </button>
        <button
          type="button"
          class="btn btn-p"
          :disabled="busy"
          @click="onAck"
        >
          我已阅读
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* 盖住抽屉和其他弹窗 */
.npop {
  z-index: 40;
}
.rc {
  width: 520px;
}
.rch {
  padding: 20px 24px 0;
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.rc .mdb {
  padding-top: 12px;
}
.rc h2 {
  margin: 0;
  font-size: 20px;
  line-height: 28px;
  font-weight: 700;
  color: var(--ink);
  overflow-wrap: anywhere;
}
.rc .mdb p {
  margin: 0;
  color: var(--ink);
  overflow-wrap: anywhere;
}
.rca {
  height: 48px;
  padding: 0 12px;
  border-radius: var(--r-ctl);
  background: var(--row-hv);
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink);
}
.rc .mdf {
  align-items: center;
}
.rcn {
  flex: 1;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
</style>
