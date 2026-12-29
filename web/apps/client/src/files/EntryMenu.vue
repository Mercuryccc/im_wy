<script setup lang="ts">
/** 一个文件或文件夹的“更多操作”菜单；没有写权限时只有查看类的操作。 */
import { computed, ref } from 'vue'
import { plainName, previewKind, spaceCaps } from '@im/core'
import type { SpaceEntry } from '@im/protocol'
import ImIcon from '../components/ImIcon.vue'
import ImPop from '../components/ImPop.vue'
import type { IconName } from '../components/icons'
import { copyLink, dialog, download, preview } from './actions'
import { spaces } from './state'

const props = defineProps<{
  entry: SpaceEntry
  /** 我对它的权限。 */
  perm: string | undefined
  /** 表格里的：鼠标移到这一行才显示。 */
  hover?: boolean
}>()

const open = ref(false)

interface Item {
  icon: IconName
  label: string
  run: () => void
  danger?: boolean
}

const groups = computed<Item[][]>(() => {
  const { entry } = props
  const { file } = entry
  const view: Item[] = []
  if (file) {
    if (previewKind(entry.name) !== 'none') view.push({ icon: 'eye', label: '在线预览', run: () => preview(entry) })
    view.push({ icon: 'download', label: '下载', run: () => download(file) })
    view.push({ icon: 'history', label: '历史版本', run: () => (dialog.value = { kind: 'versions', entry }) })
    view.push({ icon: 'send-file', label: '发到会话', run: () => (dialog.value = { kind: 'send', file }) })
  }
  view.push({ icon: 'link', label: '复制链接', run: () => void copyLink(entry) })
  // 只有自己个人空间里的文件夹能共享给指定的人
  if (entry.kind === 'dir' && spaces.value.some((s) => s.id === entry.space_id && s.kind === 'personal')) {
    view.push({ icon: 'share', label: entry.share_count ? '共享设置' : '共享给同事', run: () => (dialog.value = { kind: 'share', entry }) })
  }
  if (!spaceCaps(props.perm).write) return [view]
  return [
    view,
    [
      { icon: 'mark-text', label: '重命名', run: () => (dialog.value = { kind: 'rename', entry }) },
      { icon: 'folder', label: '移动到…', run: () => (dialog.value = { kind: 'move', entry }) },
    ],
    [{ icon: 'trash', label: '删除', danger: true, run: () => (dialog.value = { kind: 'delete', entry }) }],
  ]
})

function onItem(item: Item): void {
  open.value = false
  item.run()
}
</script>

<template>
  <ImPop
    :open="open"
    placement="bottom-end"
    role="menu"
    label="更多操作"
    focus-on-open
    @close="open = false"
  >
    <template #trigger>
      <button
        type="button"
        class="ib"
        :class="{ 'sm mo': hover }"
        :aria-label="`${plainName(entry.name)} 的更多操作`"
        title="更多操作"
        aria-haspopup="menu"
        :aria-expanded="open"
        @click.stop="open = !open"
        @dblclick.stop
      >
        <ImIcon
          name="more"
          :size="18"
        />
      </button>
    </template>
    <div class="menu">
      <template
        v-for="(items, i) in groups"
        :key="i"
      >
        <hr v-if="i">
        <button
          v-for="item in items"
          :key="item.label"
          type="button"
          role="menuitem"
          :class="{ dg: item.danger }"
          @click.stop="onItem(item)"
        >
          <ImIcon
            :name="item.icon"
            :size="16"
          />{{ item.label }}
        </button>
      </template>
    </div>
  </ImPop>
</template>
