<script setup lang="ts">
/**
 * 打开聊天记录：按顺序显示全部条目（原发送者姓名、时间、内容）。图片能点开看大图，文件能预览、下载、存入文件库；
 * 嵌套的聊天记录只有标题，不能再点开（messages.md「chat_record」）。原型没有画（待确认）。
 */
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { STICKER_BOX, fitImage, formatMessageTime, recordEntries, type MessageFile, type StoredConversation } from '@im/core'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import ImMarkdown from '../components/ImMarkdown'
import { revealFile } from '../desktop/download'
import SaveDialog from '../files/SaveDialog.vue'
import { isAppLink } from '../files/app-link'
import { openLink } from '../files/links'
import { downloadFile, isDownloaded, isInterrupted, savedPathOf, storedInOf } from '../im/transfers'
import { openPreview, openSource, target as previewing } from '../preview/state'
import AiSources from './AiSources.vue'
import AppCard from './AppCard.vue'
import FileCard from './FileCard.vue'
import ImageCard from './ImageCard.vue'
import ImageViewer from './ImageViewer.vue'
import StickerThumb from './StickerThumb.vue'

const props = defineProps<{ title: string; content: unknown; conv: StoredConversation }>()
const emit = defineEmits<{ close: [] }>()

const entries = computed(() => recordEntries(props.content))
const images = computed(() => entries.value.flatMap((e) => (e.file?.kind === 'image' && e.file.id ? [e.file] : [])))
const viewing = ref<number>()
const saving = shallowRef<MessageFile>()
const closeBtn = ref<HTMLButtonElement>()
let restoreFocus: HTMLElement | null = null

function stickerSize(f: MessageFile): { width: string; height: string } {
  const size = fitImage(f.width, f.height, STICKER_BOX, 24) ?? { width: 120, height: 120 }
  return { width: `${size.width}px`, height: `${size.height}px` }
}

function reveal(f: MessageFile): void {
  const path = savedPathOf(f.id)
  if (path) void revealFile(path)
}

/** 大图、文件预览、存入文件库开在上面时，Esc 归它们。 */
function onKey(e: KeyboardEvent): void {
  if (e.key !== 'Escape' || viewing.value !== undefined || saving.value || previewing.value) return
  e.stopPropagation()
  emit('close')
}

onMounted(() => {
  restoreFocus = document.activeElement as HTMLElement | null
  document.addEventListener('keydown', onKey, true)
  closeBtn.value?.focus()
})
onBeforeUnmount(() => {
  document.removeEventListener('keydown', onKey, true)
  restoreFocus?.focus?.()
})
</script>

<template>
  <!-- 文件预览盖在工作区里、比弹窗低一层：预览期间先藏起来，关掉预览再回来 -->
  <div
    v-show="!previewing"
    class="scrim cen"
    @pointerdown.self="emit('close')"
  >
    <div
      class="mdl lg rd"
      role="dialog"
      aria-modal="true"
      :aria-label="title"
    >
      <div class="mdh">
        <div class="rt">
          <h2 class="ell">
            {{ title }}
          </h2>
          <p class="num">
            共 {{ entries.length }} 条
          </p>
        </div>
        <button
          ref="closeBtn"
          type="button"
          class="ib"
          aria-label="关闭"
          @click="emit('close')"
        >
          <ImIcon
            name="close"
            :size="20"
          />
        </button>
      </div>
      <ol
        class="rl"
        tabindex="0"
        aria-label="聊天记录条目"
      >
        <li
          v-for="(e, i) in entries"
          :key="i"
        >
          <ImFace
            :name="e.senderName"
            :shape="e.senderKind === 'user' ? 'person' : 'square'"
            :size="32"
            aria-hidden="true"
          />
          <div class="rb">
            <span class="who">
              <b>{{ e.senderName }}</b>
              <span
                v-if="e.ai"
                class="tg am"
              >AI</span>
              <span class="num">{{ e.sentAt ? formatMessageTime(e.sentAt) : '' }}</span>
            </span>
            <ImageCard
              v-if="e.file?.kind === 'image'"
              :file="e.file"
              @open="viewing = images.indexOf(e.file)"
            />
            <div
              v-else-if="e.file?.kind === 'sticker'"
              :style="stickerSize(e.file)"
            >
              <StickerThumb
                :file-id="e.file.id"
                original
              />
            </div>
            <FileCard
              v-else-if="e.file"
              :file="e.file"
              :mine="false"
              :instant="false"
              :downloaded="isDownloaded(e.file.id)"
              :interrupted="isInterrupted(e.file.id)"
              :saved="!!savedPathOf(e.file.id)"
              :stored="storedInOf(e.file.id)"
              :sending="false"
              @download="downloadFile(e.file)"
              @reveal="reveal(e.file)"
              @preview="openPreview({ file: e.file, info: title })"
              @store="saving = e.file"
            />
            <ImMarkdown
              v-else-if="e.app?.kind === 'markdown'"
              class="tx"
              :text="e.app.text"
              :cites="e.sources?.map((s) => s.no)"
              :linkable="e.ai ? isAppLink : undefined"
              @open="openLink"
              @cite="(no) => openSource(e.sources!.find((s) => s.no === no)!)"
            />
            <AppCard
              v-else-if="e.app"
              :view="e.app"
              :from="e.senderName"
              @open="openLink"
            />
            <p
              v-else-if="e.segments.length"
              class="tx"
            >
              <template
                v-for="(seg, k) in e.segments"
                :key="k"
              >
                <a
                  v-if="seg.type === 'link' && (!e.ai || isAppLink(seg.href))"
                  :href="seg.href"
                  target="_blank"
                  rel="noopener noreferrer"
                  @click="openLink($event, seg.href)"
                  @auxclick="openLink($event, seg.href)"
                >{{ seg.text }}</a>
                <template v-else>
                  {{ seg.text }}
                </template>
              </template>
            </p>
            <p
              v-else
              class="tx oth"
            >
              {{ e.summary }}
            </p>
            <AiSources
              v-if="e.sources"
              :sources="e.sources"
              @open="openSource"
            />
            <span
              v-if="e.ai"
              class="help"
            >由 AI 生成，仅供参考</span>
          </div>
        </li>
      </ol>
    </div>
    <SaveDialog
      v-if="saving"
      :file="saving"
      :conv="conv"
      @close="saving = undefined"
    />
    <ImageViewer
      v-if="viewing !== undefined"
      :images="images"
      :start="viewing"
      @close="viewing = undefined"
      @download="downloadFile"
    />
  </div>
</template>

<style scoped>
/* 条目少时跟着内容矮下来 */
.rd {
  max-height: min(720px, calc(100% - 48px));
}
.rt {
  min-width: 0;
}
.rt p {
  margin: 0;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.rl {
  flex: 1;
  min-height: 0;
  margin: 0;
  padding: 12px 24px 24px;
  border-top: 1px solid var(--hl);
  list-style: none;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.rl li {
  display: flex;
  gap: 12px;
}
.rb {
  min-width: 0;
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 4px;
}
/* 很长的代码行在自己的框里横向滚动，不撑宽弹窗 */
.rb > * {
  max-width: 100%;
}
.who {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.who b {
  font-size: 13px;
  font-weight: 500;
  color: var(--ink2);
}
.tx {
  margin: 0;
  font-size: 14px;
  line-height: 22px;
  color: var(--ink);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.tx.oth {
  color: var(--ink2);
}
</style>
