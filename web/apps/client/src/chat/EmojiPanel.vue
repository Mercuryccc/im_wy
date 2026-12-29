<script setup lang="ts">
/**
 * 表情面板（输入区“表情”按钮弹出）：两页——
 * - 表情：常用的一组 Unicode 字符，点了插入输入框（写在文字消息里，不引入图片资源）；
 * - 收藏：本人的收藏表情（stickers.md），点了直接发出；“+”从本机图片添加；
 *   拖动调整顺序，右键（或键盘的菜单键）可以“移到最前”“删除”。
 * 原型没画收藏表情的面板，样式沿用表情面板和分段控件（待确认）。只显示和抛出事件，数据由聊天区给出。
 */
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { STICKER_EXTENSIONS } from '@im/core'
import { StickerMaxCount, type Sticker } from '@im/protocol'
import ImIcon from '../components/ImIcon.vue'
import ImSeg from '../components/ImSeg.vue'
import StickerThumb from './StickerThumb.vue'

/** 表情页的表情：常用的一组 Unicode 字符。 */
const EMOJIS = [
  '😀', '😄', '🙂', '😉', '😊', '😍', '🤔', '😎', '😴', '🤗',
  '😭', '😤', '😡', '😱', '🤯', '🥳', '👍', '👎', '👌', '✋',
  '👏', '🙏', '💪', '🤝', '❤️', '💔', '✨', '🔥', '🎉', '🏁',
  '✅', '❌', '⚠️', '❗', '❓', '📌', '📎', '📅', '⏰', '☕',
]

const ACCEPT = STICKER_EXTENSIONS.map((e) => `.${e}`).join(',')
/** 拖动时放进 dataTransfer 的类型：只认面板里自己拖的表情，不和拖文件发消息混在一起。 */
const DRAG_TYPE = 'application/x-im-sticker'

const props = defineProps<{
  stickers: Sticker[]
  /** 收藏列表取到过。 */
  loaded: boolean
  /** 第一次取收藏列表失败。 */
  failed: boolean
  /** 正在从本机添加的个数。 */
  adding: number
}>()

const emit = defineEmits<{
  emoji: [emoji: string]
  sendSticker: [sticker: Sticker]
  addSticker: [file: File]
  deleteSticker: [id: number]
  moveSticker: [id: number, to: number]
  /** 切到“收藏”页：没取过或过期了就取列表。 */
  needStickers: []
}>()

const tab = defineModel<'emoji' | 'sticker'>('tab', { default: 'emoji' })
const tabs = computed(() => [
  { value: 'emoji', label: '表情' },
  { value: 'sticker', label: '收藏', count: props.loaded ? props.stickers.length : undefined },
])
const tabModel = computed({
  get: () => tab.value,
  set: (v: string) => (tab.value = v === 'sticker' ? 'sticker' : 'emoji'),
})

const root = ref<HTMLElement>()
const file$ = ref<HTMLInputElement>()
const full = computed(() => props.stickers.length >= StickerMaxCount)

onMounted(() => {
  if (tab.value === 'sticker') emit('needStickers')
})
watch(tab, (t) => {
  menu.value = null
  if (t === 'sticker') emit('needStickers')
})

// ---- 右键菜单：移到最前、删除 ----

const menu = ref<{ id: number; index: number; left: number; top: number } | null>(null)

function openMenu(e: MouseEvent, s: Sticker, index: number): void {
  const box = root.value?.getBoundingClientRect()
  const cell = (e.currentTarget as HTMLElement).getBoundingClientRect()
  if (!box) return
  // 鼠标右键按点击位置，键盘的菜单键按格子位置；菜单宽 168，放不下时往左挪
  const x = e.clientX || cell.left + cell.width / 2
  const y = e.clientY || cell.bottom
  menu.value = {
    id: s.id,
    index,
    left: Math.max(8, Math.min(x - box.left, box.width - 176)),
    top: Math.max(8, y - box.top),
  }
  void nextTick(() => root.value?.querySelector<HTMLElement>('.stk-menu button')?.focus())
}

function onRootPointerDown(e: PointerEvent): void {
  if (menu.value && !(e.target as HTMLElement).closest('.stk-menu')) menu.value = null
}

function pick(action: 'front' | 'delete'): void {
  const m = menu.value
  menu.value = null
  if (!m) return
  if (action === 'front') emit('moveSticker', m.id, 0)
  else emit('deleteSticker', m.id)
}

// ---- 拖动排序 ----

const dragId = ref<number | null>(null)
const overIndex = ref<number | null>(null)

function onDragStart(e: DragEvent, s: Sticker): void {
  menu.value = null
  dragId.value = s.id
  if (e.dataTransfer) {
    e.dataTransfer.effectAllowed = 'move'
    e.dataTransfer.setData(DRAG_TYPE, String(s.id))
  }
}

function onDragOver(e: DragEvent, index: number): void {
  if (dragId.value === null) return
  e.preventDefault()
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'
  overIndex.value = index
}

function onDrop(e: DragEvent, index: number): void {
  if (dragId.value === null) return
  e.preventDefault()
  e.stopPropagation()
  emit('moveSticker', dragId.value, index)
  onDragEnd()
}

function onDragEnd(): void {
  dragId.value = null
  overIndex.value = null
}

// ---- 从本机添加 ----

function onFiles(e: Event): void {
  const input = e.target as HTMLInputElement
  const files = Array.from(input.files ?? [])
  input.value = ''
  for (const f of files) emit('addSticker', f)
}
</script>

<template>
  <div
    ref="root"
    class="emoji-panel"
    @pointerdown="onRootPointerDown"
  >
    <ImSeg
      v-model="tabModel"
      class="ep-tabs"
      aria-label="表情分类"
      :options="tabs"
    />

    <div
      v-if="tab === 'emoji'"
      class="ep-body emo-grid"
    >
      <button
        v-for="e in EMOJIS"
        :key="e"
        type="button"
        class="emoji"
        :aria-label="e"
        @mousedown.prevent
        @click="emit('emoji', e)"
      >
        {{ e }}
      </button>
    </div>

    <template v-else>
      <div
        v-if="!loaded"
        class="ep-body ep-note"
      >
        <template v-if="failed">
          收藏的表情没有取到
          <button
            type="button"
            class="btn btn-t btn-sm"
            @click="emit('needStickers')"
          >
            <ImIcon
              name="refresh"
              :size="14"
            />重试
          </button>
        </template>
        <template v-else>
          正在取收藏的表情…
        </template>
      </div>
      <div
        v-else
        class="ep-body stk-grid"
        @dragover.prevent
        @drop.prevent="onDragEnd"
      >
        <button
          type="button"
          class="stk stk-add"
          :disabled="adding > 0 || full"
          :aria-label="adding > 0 ? '正在添加表情' : '从本机图片添加表情'"
          :title="full ? `收藏的表情已满 ${StickerMaxCount} 个` : '从本机图片添加（GIF、PNG、JPG、WebP，不超过 1 MB）'"
          @click="file$?.click()"
        >
          <span
            v-if="adding > 0"
            class="num"
          >…</span>
          <ImIcon
            v-else
            name="plus"
            :size="20"
          />
        </button>
        <div
          v-for="(s, i) in stickers"
          :key="s.id"
          class="stk-cell"
          :class="{ over: overIndex === i && dragId !== s.id, dragging: dragId === s.id }"
          draggable="true"
          @dragstart="onDragStart($event, s)"
          @dragover="onDragOver($event, i)"
          @drop="onDrop($event, i)"
          @dragend="onDragEnd"
        >
          <button
            type="button"
            class="stk"
            :aria-label="`发送收藏的表情 ${i + 1}`"
            aria-haspopup="menu"
            @click="emit('sendSticker', s)"
            @contextmenu.prevent="openMenu($event, s, i)"
          >
            <StickerThumb
              :file-id="s.file.id"
              :alt="`收藏的表情 ${i + 1}`"
            />
          </button>
        </div>
        <p
          v-if="!stickers.length"
          class="ep-empty"
        >
          还没有收藏的表情。点“+”从本机添加，或在聊天里的图片、表情上选“添加到表情”。
        </p>
      </div>
      <p
        v-if="loaded"
        class="ep-foot"
      >
        <span class="num">{{ stickers.length }} / {{ StickerMaxCount }}</span>
        <span>拖动调整顺序 · 右键移到最前或删除</span>
      </p>
      <input
        ref="file$"
        type="file"
        multiple
        hidden
        :accept="ACCEPT"
        @change="onFiles"
      >
    </template>

    <div
      v-if="menu"
      class="menu stk-menu"
      role="menu"
      aria-label="收藏的表情"
      :style="{ left: `${menu.left}px`, top: `${menu.top}px` }"
      @keydown.esc.stop="menu = null"
    >
      <button
        v-if="menu.index > 0"
        type="button"
        role="menuitem"
        @click="pick('front')"
      >
        <ImIcon
          name="pin"
          :size="16"
        />移到最前
      </button>
      <button
        type="button"
        class="dg"
        role="menuitem"
        @click="pick('delete')"
      >
        <ImIcon
          name="trash"
          :size="16"
        />删除
      </button>
    </div>
  </div>
</template>

<style scoped>
/* 宽 320：表情页 8 列，收藏页 5 列；两页一样高，切换时面板不跳（浮层不会因为内容变高重新定位） */
.emoji-panel {
  position: relative;
  width: 320px;
  height: 256px;
  box-sizing: border-box;
  padding: 8px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.ep-tabs {
  align-self: flex-start;
}
.ep-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
}
.emo-grid {
  display: grid;
  grid-template-columns: repeat(8, 1fr);
  align-content: start;
  gap: 2px;
}
.emoji {
  width: 34px;
  height: 34px;
  padding: 0;
  border: 0;
  border-radius: var(--r-ctl-sm);
  background: none;
  font-size: 20px;
  line-height: 1;
  display: inline-flex;
  align-items: center;
  justify-content: center;
}
.emoji:hover {
  background: var(--hv);
}
.ep-note {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 8px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
}
.stk-grid {
  display: grid;
  grid-template-columns: repeat(5, 1fr);
  align-content: start;
  gap: 6px;
}
.stk-cell {
  border-radius: var(--r-ctl-sm);
}
.stk-cell.over {
  box-shadow: inset 2px 0 0 var(--link);
}
.stk-cell.dragging {
  opacity: 0.4;
}
.stk {
  width: 56px;
  height: 56px;
  padding: 4px;
  border: 0;
  border-radius: var(--r-ctl-sm);
  background: none;
  display: flex;
  align-items: center;
  justify-content: center;
}
.stk:hover {
  background: var(--hv);
}
.stk-add {
  border: 1px dashed var(--ctl-ln);
  color: var(--ink3);
}
.stk-add:disabled {
  opacity: 0.5;
}
.ep-empty {
  grid-column: 1 / -1;
  margin: 8px 4px 0;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.ep-foot {
  margin: 0;
  padding: 0 4px;
  display: flex;
  justify-content: space-between;
  gap: 8px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.stk-menu {
  position: absolute;
  z-index: 2;
}
</style>
